# Homelab fork

This branch (`homelab`) is a personal fork of CLIProxyAPI. It keeps upstream's
structure and adds the features below. Everything is built on upstream's own
machinery: the auth manager and selectors for routing, usage plugins for
statistics, the KV store for state, and `/v8/management` for endpoints.

## What it adds

### Antigravity native pass-through

`/ag/<api-key>/v1internal:*` accepts the real Antigravity agent's own protocol.
Point the client at it with:

```
CLOUD_CODE_URL=https://<hub>/ag/<api-key>
```

Requests are forwarded unchanged except for the credential and `project`, which
come from the pooled Antigravity accounts. The client's own `User-Agent` is
forwarded too.

- Model requests (`generateContent`, `streamGenerateContent`) are scheduled by
  `Manager.SelectAuthExcluding`, so `routing.strategy` and session affinity
  apply as they do for every other provider.
- Results go through `Manager.MarkResult`. A quota-exhausted 429 cools the
  credential down for that model and fails over. Short rate limits, 5xx and
  request errors go back to the client.
- A conversation stays on its account while that account can serve it and
  moves when it cannot, as often as that happens. Upstream moves a
  conversation off a resting account once and refuses the next time, so a
  conversation that found its account resting twice waited for a refill while
  other accounts had room. `MoveAntigravityConversationsAgain` in
  `sdk/cliproxy/auth/selector_antigravity_moves.go` lifts that; set it to
  false for upstream's rule. The client sees the quota error only when every
  account is out.
- Usage is published through the executor usage reporter.
- Thought signatures are recorded per credential; a history carrying another
  pooled account's signatures is cleaned with the shared scrubber.
- Account-level calls (`loadCodeAssist`, quota, model list) bypass the
  scheduler and use one stable credential.

The access key in the path is masked in access and request logs.

Code: `internal/api/modules/antigravitynative`.

### Quota tracker

`internal/quota` keeps one provider-neutral picture per credential:

- **Windows**: each limit's used percent, reset time, kind (`session` or
  `weekly`) and which models it covers.
- **Banked resets**: what each refills, how many are left, when it expires.

A provider joins by implementing `quota.Source`. A provider that reports usage
on ordinary responses can also implement `quota.LiveObserver`, which keeps
usage current at no extra upstream cost. Claude and Codex have both;
Antigravity has a source. An account of a provider with no source still
serves requests, but its limits are never read: the report leaves it out and
routing rotates it with the accounts it knows nothing about.

Codex limits are ChatGPT's (`GET chatgpt.com/backend-api/wham/usage`, and the
`X-Codex-*` figures upstream already keeps from each response). ChatGPT
reports a rate limit as a `primary` and a `secondary` window, each with its
own length; a window under a day long is a `session` one and its label comes
from the length, so nothing assumes five hours and a week. A limit of its own
for one model (`additional_rate_limits`) becomes windows that count for that
model only. `rate_limit_reset_credits` is reported as a banked reset with no
expiry that clears the account's own limit; that reading is unverified,
because no account here has held one yet. Code: `internal/quota/codex.go`.

Reads are demand-driven. A credential is read when a new session is routed,
when a request it served finishes, or when the report is requested, at most
once per 5 minutes (30 minutes while live usage is flowing), counting failed
attempts. An idle proxy reads nothing.

Each reading that differs from the last is kept as history, one KV value per
UTC day for 35 days, so the dashboard can draw how each limit filled.
State is kept in the KV store for 24 hours, so a restart shortly after a read
makes no upstream call.

Nothing depends on plan names. Every window a credential reports is checked,
so whichever limit is closest to running out decides, whether that is a
5-hour window or a small weekly allowance that fills before the 5-hour one
does. The share of a window kept free before new sessions avoid the
credential follows that window's measured fill rate: room for 20 minutes of
work at the recent pace, between 5% and 50% for a session window and between
2% and 10% for a weekly one. The pace is measured between two rises in the
reading, because some providers report whole percents.

Where the owner has set plan sizes (below), an account can also size its
reserve from the pace measured on another account of the same provider,
scaled by the two sizes: work that fills 1% of a 10x plan fills 2% of a 5x.
A new or idle account then starts with a sensible reserve instead of the
floor. The window reports whose pace it used as `pace_from`. This is the only
place routing uses plan sizes; `borrowPaceAcrossAccounts` in
`internal/quota/live.go` turns it off.

A window seen full or inside its reserve stays that way until its reset time,
however old the reading: usage only grows inside a window. A full read
(triggered by the next pick or report) corrects it after a banked reset is
redeemed.

Limits can differ per model family on one credential. Antigravity has one
allowance for Gemini models and a separate one for Claude and GPT models;
Claude has a separate weekly limit for Fable. Each window lists the models it
covers, and every routing decision uses only the windows for the model being
requested, so a credential out of Gemini quota still serves Claude requests
and the other way round.

### Per-account models

Accounts of one provider do not all have the same models. A provider can give
a model to some accounts only, as Anthropic does with Mythos. The hub asks
each account which models it has and registers models per credential from the
answer:

- A model the account lists and the built-in catalogue lacks is added, with
  the context size, output limit and reasoning levels the provider reported.
- A catalogue model the account does not list is dropped for that credential
  when another account of the same provider lists it.
- A catalogue model no account lists stays as it was, and so does a
  credential that has not reported.

A request for a model one account has then has one candidate, under every
routing strategy. Nothing is configured, and nothing reads a plan name.

A provider joins by implementing `quota.ModelLister` on its source. Claude
has one (`GET /v1/models` with the account's token), and so does Codex
(`GET chatgpt.com/backend-api/codex/models`). ChatGPT lists only the models
the asking Codex version can use, so the hub asks as a version newer than
any and gets everything the account has. That is how a model newer than the
built-in catalogue, such as one a Codex release just added, becomes
routable without waiting for a catalogue update. The hub reads the list
with a quota read, at most once per 6 hours per credential, and keeps it in
the KV store for 30 days, so a restart knows it without asking. A failed read
is tried again no sooner than the next quota read. When a list changes, or an
account is paused or removed, the hub registers the provider's credentials
again.

Code: `internal/quota/models.go`, `sdk/cliproxy/account_models.go`.

### Limits that cover more models than they name

A provider can count a model against a limit named after another one.
Anthropic counts Mythos against the "Weekly Fable limit", and its usage report
names only Fable. The responses say more. Anthropic puts a limit's figures on
a response only when the response's model draws on that limit, so a Mythos
response carries the Fable limit and an Opus response does not.

CLIProxyAPI already keeps the last response's figures per credential and
model. The tracker reads them there: a scoped window also covers every model
whose latest response reported it. Those models are listed in the window's
`also_models`, and routing, the hold and the report treat them like the models
the window names. A model is dropped again when a newer response of its own
stops reporting the limit.

Nothing is configured and no model is named in code. A model counts against a
scoped limit from its first finished request on that account. What was
learned is kept in the KV store for 30 days, so a restart knows it at once.

A provider joins by implementing `quota.ScopeObserver` on its source. Claude
has one.

Code: `internal/quota/scope.go`.

### Hold for work only one account can do

A model only one account can serve has nowhere else to go when that account
runs out. While a conversation on such a model is live, the account keeps a
share of every limit that model draws on, including a limit named after
another model (see above). A conversation is live for 30 minutes after its
last request.

The share is room for one hour of the exclusive work at its recent pace. The
hub takes the window's measured pace and multiplies it by the part of the
account's recent tokens that went to exclusive models. The share is between
10% and 50% of a session window and between 3% and 15% of a weekly one.

Once less than the share is left, the account is `held` for every model
another credential can serve:

- New sessions for those models go to another account. A held account ranks
  after accounts inside their ordinary reserve and after exhausted ones.
- A conversation bound to the held account is let go when its request
  finishes, as the release endpoint does, so its next request lands on
  another account and sends its prompt uncached once.
- The hold is a preference, not a refusal. When no other account can take
  the work, it is served from the held share, and a bound conversation is
  left where it is.

Requests for the exclusive models are never held back, and neither is a model
no other credential is known to serve. "Only one account" is read from the
model registry at the time of each request, so the hold ends when a second
account gains the model. Live conversations survive a restart through the KV
store.

A conversation counts once it has finished a request that carried a session
ID. A first request still running, and requests with no session, hold
nothing.

Code: `internal/quota/hold.go`.

### `soonest-reset` routing strategy

```yaml
routing:
  strategy: "soonest-reset"
  session-affinity: true
```

The aim is to end every account's week with nothing left unused, and to get
there without running an account dry early, because then all its
conversations have to move at once and each move resends a prompt uncached.

New sessions are ranked in this order:

1. **A clock that has not started** (`unstarted`): one session, see below.
2. **Accounts that would be left with quota** (`window_reset`,
   `banked_reset_expiry`): the earliest loss first, which is the weekly reset
   for the requested model or a banked reset expiring unredeemed. Ties fall
   back to the next deadline. Quota that expires first is used first.
3. **Accounts with nothing at stake or no data** (`no_deadline`, `unknown`),
   rotated evenly.
4. **Accounts on pace** (`on_pace`): the work already on them uses their
   quota up before it resets. The one least over comes first.
5. **Accounts inside their reserve** (`near_limit`), then **exhausted** ones,
   then those **holding** what they have left for work only they can serve.

Step 4 is what splits the burn. Each weekly window has a heading: its usage
plus its pace over the last day times the hours to its reset
(`pace_percent_per_hour`, `heading_percent`). At 100 or more the account
needs no more work, so the next session goes to the next account that does.
Each account ends up with the work it takes to finish at its own reset, and
no more. A day is the span because it evens out the hours nobody is working.
The pace is the provider's own percent, so use outside the proxy counts and
plan sizes play no part. A banked reset about to lapse is drained whatever
the pace. Until a window has been watched for an hour it has no heading and
is ranked by its reset alone.

The reserve and the hold look at the clock too. Each is room for some
minutes of work, and work after a refill needs none kept, so both shrink to
nothing over the last minutes before a window resets.

An account that will not be renewed loses what it has left when it ends, not
at its next reset. So an account's end date is a deadline like any other,
and it decides only once it comes before the account's next reset: the last
window. Before that nothing changes, because what any account leaves unused
is lost at its reset anyway. The basis reads `account_ends`, and the heading
is measured to the end. The date is the owner's (`PUT .../quota/end`), who
may know they will cancel a trial, or the provider's when it says the
subscription will not renew; the owner's wins. A provider joins by
implementing `quota.SubscriptionReader`, read with a quota read at most once
per 6 hours. Codex has one (`GET chatgpt.com/backend-api/accounts/check/...`:
renewal date, cancel date, and whether the current period is free). Claude
reports only a status and Antigravity only a plan name, so neither is read.
Code: `internal/quota/ends.go`.

A long limit starts counting down at its first use. An account that has
never been used, or whose week has just rolled over, has no deadline, so it
would rank behind every account that has one and sit untouched while its next
reset slips a day for every day it idles. One new session is therefore sent
to such an account first (`unstarted`), ahead of any deadline. The tracker is
told, marks the window `starting`, and ranks the account as usual again. The
provider's next report shows the clock. If it still shows none 15 minutes
later, another session is sent. Session windows are left out.

Antigravity reports a window nobody has used with a reset time of "now plus
the whole window", which moves with every read. The tracker reads that as a
clock that has not started, not as a deadline.

It runs as the session-affinity fallback, so bound sessions keep their
credential. After a restart, when bindings are gone, a session seen within
the last hour goes back to the credential that served it (from the cache
tallies below), unless that credential is exhausted.

Code: `sdk/cliproxy/auth/selector_soonest_reset.go`,
`internal/quota/pace.go`, `internal/quota/start.go`.

### Cache health

`internal/cachehealth` is a usage plugin. From the canonical token breakdown it
tallies, per credential and per conversation, how much input was read from
cache, written to it, or sent uncached. A turn that should have read its
previous prompt and did not is classified as an account change, an idle gap or
unexplained. A conversation is flagged as rewriting when unexplained cold
turns number at least two and at least one request in ten. Compactions and side requests on another model are not counted.

Tallies live in the KV store: one value per UTC day (90-day TTL) and the 200
most recent conversations (7-day TTL), written every 15 minutes when changed
and on shutdown.

The tracker also works out how long a conversation's prompt stays cached. A
conversation is worth keeping on its account only while its prompt is still
cached there; after that it can go wherever a new one would. The lifetime
differs by model, and for some providers by conversation, so it is found in
two ways.

A provider that names the lifetime it writes with (Claude: five minutes or an
hour, set by each request) has said it outright. A conversation is given the
longest lifetime that at least half of its own cache writes were made with,
counted since its last compaction.

For the rest it is learned per model. Every turn that comes back on the same
account, with a prompt that could have been cached, is counted under how long
the conversation had been quiet and whether it read its prompt from cache. A
pause length speaks once it has 5 turns: warm at 70% read from cache, cold at
30%. The lifetime is the upper end of the shortest pause length shown cold,
so a pause between the last one seen warm and the first one seen cold still
counts as warm. It is known only when a shorter pause has been seen warm
(which shows the model reports cache reads at all) and the longer pauses are
cold too. Cold turns at one pause length and warm ones at a longer mean the
model's conversations do not share a lifetime, and none is taken.

The lifetime is used in two places. "A session seen recently goes back to the
credential that served it" uses it in place of a fixed hour. And every 30
seconds the tracker lets go each conversation that has been quiet for longer
than its known lifetime: its session-affinity binding is dropped, so its next
request is routed like a new conversation's. Nothing steers it away from the
account it was on. Where no lifetime is known, `routing.session-affinity-ttl`
(one hour on edge-1) decides as before. The log line is `cache: a
conversation quiet past its cache lifetime is routed afresh by its next
request`.

The cache report serves the evidence as `cache_lifetimes[]`: `provider`,
`model`, `seconds`, `known`, `gaps[]` (`up_to_seconds`, `warm`, `cold`) and
`written_seconds`. The activity report gives each conversation its
`cache_seconds` when known.

Code: `internal/cachehealth/lifetime.go`, `internal/cachehealth/lapse.go`.

### Usage and what it was worth

The day tallies the cache report reads also say how much was used, so the hub
can report tokens by day, provider, model and account for up to 90 days. The
accounts are subscriptions and nothing is billed by the token, so the cost it
reports is what the same tokens would have cost at list prices. Set against
what an account costs a month, that says what the subscription returned.

Prices are LiteLLM's published list, the same one T3 Code reads
(`model_prices_and_context_window.json` in `BerriAI/litellm`). The hub reads it
only when the usage report is asked for, at most once a day, and once more for
each model the list does not name, in case the list was read before the model
came out. The parsed list is kept in the KV store, so a restart or an
unreachable GitHub leaves the last prices in place. A model takes the price
under its own name, else its maker's, and the reasoning level or context
variant on the end of the hub's name for it is dropped. The list's batch,
priority and large-prompt prices are not used, because a day's tally does not
say which requests they applied to.

A model the list does not have is counted and costs nothing until the owner
gives it a price (`PUT /v8/management/observability/usage/price`). The owner's
price comes before the list's, so it also corrects a price the list has wrong.
Nothing asks for one.

Tallies by model began a day after tallies by account, so the first days hold
use with no model on record. That use is valued at what its provider's priced
models cost on average over the range, kind by kind, and every level says how
much of its cost is such an estimate (`estimated_cost`). A provider with no
priced use in the range has no average, and its unrecorded use stays unpriced.

Three things are tallied for this that were not before, all from 2026-12-12:

- Cache writes by the lifetime the provider named. Providers charge more for a
  write kept an hour than for a short one. Writes with no named lifetime, which
  is every write from before that date, are split the way the model's named
  writes have been.
- Each model's tokens on each account. An account's cost depends on which
  models it served. For use from before that date, and for the earlier part of
  that day, an account's tokens are priced at the mix of models its provider
  served that day, and the account is marked `estimated`.
- How many conversations began each day, leaving out the ones another
  conversation spawned.

What an account costs a month is the owner's to say
(`PUT /v8/management/routing/quota/cost`). No provider reports a price and
none is read from a plan's name. Routing does not use it.

Code: `internal/usagereport`, `internal/prices`, `internal/cachehealth/usage.go`,
`internal/quota/costs.go`.

### Recent problems

`internal/problems` is a usage plugin that keeps a short list of what went
wrong, so no request log has to be kept. Every failed upstream try becomes a
line with its kind (`rate_limited`, `auth`, `overloaded`, `upstream`,
`request`, `truncated`, `network`), credential, model, status and the
provider's own words, shortened and with anything secret-looking cut out
(address queries, tokens, keys, the name part of an email). The same trouble
within ten minutes is one line with a count. A try counts as recovered when
its request then goes through: the same inbound request retried by the proxy,
or a later request of the same conversation and model. A conversation that is
answered by a different credential than last time becomes a `moved` line, with
the failure seen before it on the credential it left, if any.

A request for a model no credential offers is refused before any provider is
asked, so it has no usage record. The handler tells the tracker itself, once
per request (`sdk/api/handlers/unknown_model.go`, `NoteUnknownModel`), and it becomes an `unknown_model` line with the model's
name and no credential. It counts as recovered once a request for that model
goes through. This is what a client sees when a provider has given an account
a model the hub has not heard of, or when the client is set up with a wrong
name.

The list holds 400 lines for 7 days in the KV store, written every 5 minutes
when changed and on shutdown. Refusals the proxy makes without calling a
provider (every credential cooling down) produce no usage record and are not
listed.

## Dashboard

`dashboard/` is the control panel: a single-page app (Vite+, TanStack Router
and Query, Tailwind 4) drawn in the styles of the Obsidian UI
analytics-dashboard block, with brand icons from theSVG. It builds to one
file. The block is installed with the shadcn CLI
(`bunx shadcn@latest add https://www.obsidianui.dev/r/analytics-dashboard.json`)
and kept as upstream wrote it; this app uses its stylesheet and a few of its
parts and draws its own pages. The proxy serves that file (`static/management.html`) at `/dashboard` and at
every path under it, so the page has real addresses such as
`/dashboard/cache` and routes itself; `/management.html` still serves it too.
set `management.disable-auto-update-panel: true` so upstream's panel does not
replace it.

- **Quota**: each provider's pool of weekly allowance, recorded and projected,
  with burn rate, time to empty, the routing order, per-account limits and
  banked-reset advice.
- **Usage**: what the hub served and what that would have cost at list
  prices, for 7 to 90 days. Nothing was billed, so the money is called
  "Value" and the headline says "at list prices". A Value or Tokens switch
  sets what every figure counts in. The page has the total with its split by
  how tokens are charged, a bar for each day stacked by provider, and a
  breakdown by model, account or day. The account view adds what each account
  costs a month and its "Return": the value of its use over its price for
  the days counted. A figure marked "≈" is partly an estimate: use with no
  model on record valued at its provider's average, or an account's use
  priced at its provider's mix of models. A dotted underline marks a value
  that leaves out tokens with no price. A model the price list does not have
  shows "Set price" where its value would be, which opens a dialog for the
  owner's price in dollars a million tokens; a model priced that way is
  tagged "Your price", and the tag opens the dialog again. Models under 1%
  fold into one row. With no price list the page counts in tokens only.
- **Activity**: the one list of conversations (last hour or last day) with
  the account each is on, how its cache is doing, and a Move action that
  routes its next request afresh; and the problems of the last day.
- **Cache**: share of input read from cache by day, account and model, what
  that saved at list prices, and the conversations whose cache is not
  holding, each linking to its row on Activity. Plain volume is on Usage.
- **Accounts**: state of each credential with its tightest limit, plan size,
  the models only it has, pause and resume, sign-in and removal. The Manage
  dialog has an "Ends" row with a date field for an account that will not be
  kept; a row shows "Ends Dec 17" once one is known, or "Free until Jan 11"
  while the provider says the current period is free and will renew. A
  "Price" row takes what the account costs a month, with 0 for a free one;
  Usage sets it against what the account's use was worth. Every limit
  is on Quota, where an account keeping a share for exclusive work shows
  "Holding", or "Held" once it is inside that share.
  Each provider's card also carries its health and its models. The header
  shows a pill only when something is wrong: "Limits unreadable" (the hub has
  no reader for the provider), "Model list failing" (an account whose limits
  were read still has no model list), and one per kind of failure that did
  not recover in the last hour, which links to Activity. A "Models" row at
  the foot opens the list of what the hub offers; it is closed until opened.
  Each model shows its id and context size (none for a model with no
  context window, such as an image model), and one word where it applies:
  "New" for a model its accounts began listing in the last 14 days, and
  "1 account". A catalogue model no account lists says so in its tip only.
  Clicking a model copies its id. A request for a model nobody offers is an
  "Unknown model" line on Activity. It is not in the status bar, which only
  holds what the owner can act on.

Each kind of data has one home: limits on Quota, tokens and their value on
Usage, conversations on Activity, cache totals on Cache, account state on
Accounts. Other pages show a summary
that links there, not the same table again.

It asks providers nothing by itself: it polls the quota report with
`refresh=none`, and asks for `refresh=due` only when the page is opened or
the tab regains focus.

```sh
cd dashboard
bun install
HUB_URL=https://your-hub:8317 bun run dev   # proxies the API to a running hub
bun run check                               # format, lint, types, knip, tests
bun run build                               # dist/index.html
```

`dashboard/go.mod` only keeps Go tooling out of `node_modules`.

## Management API

Both endpoints need the management key and are read-only. The proxy never
redeems a banked reset.

### `GET /v8/management/routing/quota`

Query: `model` (return only the order this model gets), `refresh`:

- `due` (default): credentials last read more than
  `min_refresh_interval_seconds` ago are re-read in the background.
- `none`: answer from what is known and ask no provider. A page that stays
  open should use this between the moments someone looks at it.
- `all` (or `true`): read every credential first.

| Field | Meaning |
|---|---|
| `strategy` | Active routing strategy. |
| `min_refresh_interval_seconds` | Shortest gap between two reads of one credential. |
| `accounts[]` | `auth_index`, `provider`, `label`, `plan`, `checked_at` (last full read), `usage_at` (last usage figures), `error`. |
| `accounts[].models`, `accounts[].exclusive_models` | The model IDs the account reports, and those among them no other credential can serve. Absent for providers that cannot list models. |
| `accounts[].windows[]` | `id`, `kind`, `label`, `models`, `except_models`, `also_models` (models the limit covers beyond those it names), `used_percent`, `resets_at`, `burn_percent_per_minute` (measured, omitted while zero), `reserve_percent`, `hold` while a share is kept for exclusive work (`percent`, `models`, `conversations`, `until`), `starting` once a session has been sent to start the window's clock, and on weekly windows `pace_percent_per_hour` and `heading_percent`. |
| `accounts[].banked_resets[]` | `id`, `label`, `clears` (window IDs), `count`, `expires_at`, `usable`, `requires_limit`, `unavailable_reason`. |
| `routing[]` | One entry per `provider` and model family: `models` (name fragments the order applies to; absent means every model no other entry of the provider names) and `order[]` of `rank`, `auth_index`, `label`, `deadline`, `basis`, `basis_id`, `blocked`. |
| `recommendations[]` | One per banked reset: `action`, `reason`, `message`, `urgency`, `expires_at`, `redeem_by`, `refills[]`. |

`basis` is one of `unstarted`, `window_reset`, `banked_reset_expiry`,
`no_deadline`, `on_pace`, `near_limit`, `exhausted`, `held`, `unknown`. With `model` set, `order[]`
lists only the accounts that can serve that model.

`action` is one of `redeem_now` (a limit is used up on every account of the
provider), `redeem_before_expiry`, `let_expire` (nothing to refill) or `hold`.
`urgency` is `urgent`, `soon` or `none`.

### `PUT /v8/management/routing/quota/size`

Body: `{"auth_index": "...", "size": 5}`. Sets a credential's plan size: how
much allowance its limits hold relative to a base plan (5 for a "5x" plan, 1
by default, 0.1 to 100). The owner sets it; it is never read from a provider's
plan name. Routing uses it only to scale a borrowed pace between sized
accounts when sizing a reserve. It is kept in the KV store with no
expiry and reported as `accounts[].size`, with `accounts[].size_set` saying
whether the owner set it (routing ignores sizes nobody set). The dashboard
counts each percent of an account as that many pool points, so a 10x and a 5x
make a 1500% pool.

### `PUT /v8/management/routing/quota/end`

Body: `{"auth_index": "...", "ends_at": "2027-01-11T12:59:59Z"}`; a null or
missing `ends_at` clears it. Records when the owner says a credential stops
for good. It is kept in the KV store with no expiry. The quota report carries
the result as `accounts[].ends_at` (the owner's date, else the provider's
when it will not renew), `accounts[].ends_set` (the owner set it) and
`accounts[].subscription` (`renews_at`, `ends_at`, `free_until`, as the
provider reports them).

The report also carries `accounts[].measured` once enough use has been seen:
`tokens_per_percent` (weighted tokens it has taken to move the weekly limit by
one percent, with cache reads counted at a tenth) and `percent` (how much
movement that rests on). It is the check on `size`: an account twice the size
takes twice the tokens per percent. It is rough: use of an account outside
the proxy moves its limit without tokens being seen, which makes it look
smaller, and every model's tokens count the same though providers charge
models differently, so accounts that carried different work can differ either
way. Setting a size leaves the measure alone; old evidence is halved past
200% of movement, so a changed plan shows within a few weeks.

### `PUT /v8/management/routing/quota/cost`

Body: `{"auth_index": "...", "monthly_cost": 200}` in US dollars. Zero is a
free account, and a null or missing `monthly_cost` clears it. It is kept in
the KV store with no expiry and comes back as `accounts[].monthly_cost` in the
quota report. The usage report sets it against what the account's use was
worth.

### `GET /v8/management/routing/quota/history`

Query: `days` (default 14, max 35). Asks no provider.

| Field | Meaning |
|---|---|
| `from`, `to` | The span covered. |
| `persisted` | `false` when the KV store is off and history is memory-only. |
| `accounts[]` | `auth_index`, `provider`, `label`, `windows[]`. |
| `accounts[].windows[]` | `id`, `kind`, `label`, `models`, `except_models` (the window's current details), `points[]`, and on long windows `ended[]`. |
| `ended[]` | One entry per period that finished inside the report: `t` (when it reset) and `u` (percent used when last read before that). What was left was lost. This is the score the routing is kept by. |
| `points[]` | `t` (Unix seconds), `u` (used percent), `r` (the window's reset time in Unix seconds, absent while unknown). A point is written only when a reading changes. |

### `GET /v8/management/observability/cache`

Query: `days` (default 7, max 90), `limit` (conversations, default 50, 0 for
all held).

| Field | Meaning |
|---|---|
| `from_date`, `to_date` | Reported UTC days, inclusive. |
| `persisted` | False when no KV store is available. |
| `total`, `moves`, `resent_tokens` | Across the reported days. |
| `accounts[]` | `auth_index`, `provider`, `label`, `total`, `last_hour` (memory only), `days[]`. |
| `conversations[]` | `session_id`, `provider`, `models`, `started_at`, `last_at`, `accounts`, `moves`, `resent_tokens`, `compactions`, `cold_requests`, `cache_reporting`, `verdict`, `total`. |
| `models[]` | The same tally per model: `provider`, `model`, `total`. Largest input first. |
| `findings[]` | `severity`, `code`, `message`, and `session_id` or `auth_index`. |

Token totals carry `requests`, `input_tokens`, `uncached_tokens`,
`cache_read_tokens`, `cache_write_tokens`, `output_tokens` and `hit_rate`
(cache reads as a share of input, 0 to 1).

`verdict` is `healthy`, `moved` or `rewriting`. `rewriting` needs two or more
unexplained cold turns and is only given for providers that report cache
writes. `cache_reporting` is `read_write`, `read_only` or `none`.

### `GET /v8/management/observability/usage`

Query: `days` (default 7, max 90), counted in UTC days ending today. Asks no
provider.

Every level carries the same figures: `requests`, `tokens` (`input` sent
uncached, `cache_read`, `cache_write`, `output`, `total`), `cost` in US
dollars at list prices, split the same way, `cache_savings` (what the cache
reads would have cost more as plain input), `unpriced_tokens` (tokens of
models nobody has a price for) and `estimated_cost` (the part of the cost
that is use with no model on record, valued at its provider's average).

| Field | Meaning |
|---|---|
| `from_date`, `to_date` | The days covered. |
| `prices` | `source`, `fetched_at`, and `error` when the latest read of the list failed. With no `fetched_at` there are no prices and every cost is zero. |
| `total`, `conversations` | The whole range, and how many conversations began in it. |
| `days[]` | One entry per day, used or not: `date`, the figures, `conversations` and `providers[]` for that day. |
| `providers[]` | `provider`, the figures, `conversations`. |
| `models[]` | `provider`, `model` (empty for use with no model on record), `priced`, `own_price` when the owner's price is the one used, the figures, and `days[]` for the days it was used. |
| `accounts[]` | `auth_index`, `provider`, `label`, the figures, `conversations`, `first_date`, `days[]`, `estimated`, `plan_days`, and once the owner has set a price `monthly_cost` and `plan_cost`. |

`plan_days` counts the days from the account's first use in the range to the
range's end, leaving out days when none of its use could be priced, and
`plan_cost` is the monthly price over those days. `estimated` is set when part
of an account's cost is priced at its provider's mix of models rather than its
own.

### `PUT /v8/management/observability/usage/price`

Body: `{"model": "...", "input": 3, "output": 15, "cache_read": 0.3,
"cache_write": 3.75}` in US dollars a million tokens. A cache price left out
is the input price. With neither `input` nor `output` the model's price is
taken away and the list's applies again. The price is kept in the KV store
with no expiry, under the model's name without its context variant, and
covers the name with any reasoning level on its end. It comes back as
`models[].own_price` in the usage report.

### `GET /v8/management/providers`

What the hub can do with each provider that has an enabled account, and the
models it offers through it. Asks no provider.

- `providers[]`: `provider`, `accounts` (enabled accounts), `reads_limits`
  (the quota tracker has a source for it), `lists_models` (its accounts can
  say which models they have), `models_read_at` (the oldest of its accounts'
  lists), `models_unread` (auth indexes with no list yet), and `models[]`.
- `models[]`: `id`, `display_name`, `context_length`, `reasoning` (levels),
  `created`, `accounts` (the auth indexes that serve it), `reported` (an
  account listed it itself), `in_catalogue` (the built-in catalogue has it)
  and `first_seen` (when its accounts began listing it, absent for a model
  that was on the first list the hub ever read from them). Reported and not in the catalogue is a model the provider added since
  the catalogue was cut. In the catalogue and not reported, on a provider
  that lists models, is offered on the catalogue's word alone.

### `GET /v8/management/observability/activity`

Query: `minutes` (default 30, max 1440) and `hours` (default 24, max 168).
Asks no provider.

- `conversations`: those whose latest request ended within `minutes`, newest
  first: `session_id`, `provider`, `model` (the model with the most requests,
  so a client's side calls do not stand for it), `auth_index` (the credential
  that last served that model), `prompt_tokens` (its latest prompt size),
  `parent_session_id` (set on a side conversation, such as a subagent's;
  the dashboard folds those under their parent),
  `bound` and `bound_auth_index` (where session affinity sends its next
  request, when the lookup can see it: bindings made under a client scope
  are not visible to it, so `bound: false` does not mean free), `move_to`
  (the credential a move would send it to) or `fixed` (why it cannot be
  moved: `only_account` when no other account can serve its model, `no_room`
  when none of those has quota left for it), `started_at`, `last_at`, `moves`,
  `resent_tokens`, `verdict` and `cold_requests` (as in the cache report),
  `total`. Only finished requests
  are seen, so a conversation in the middle of a long answer shows the time
  of the request before it.
- `problems`: the lines described under Recent problems, newest first:
  `at`, `last_at`, `kind`, `count`, `recovered`, `provider`, `model`,
  `auth_index`, `from_auth_index` and `cause` (moves), `session_id`, `status`,
  `message`.
- `failing`: by kind, the tries of the last ten minutes not seen to recover.
  It is not kept across a restart.

### `POST /v8/management/routing/conversations/release`

Body: `{"session_id": "..."}`. Moves a conversation off its credential. The
session-affinity binding is dropped, and its next request goes to another
credential: the first in routing order, other than the one it was on, that
serves its model and has quota left for it. An account inside its ordinary
reserve counts; one that is used up, or is holding what it has left for work
only it can serve, does not. A request still running when the call is made
cannot send it back. The answer carries `move_to`, the credential the hub
expects it to land on.

The next request sends its prompt uncached. An Antigravity conversation also
loses the thought signatures its earlier accounts produced, as it does when
it moves because an account ran out.

A conversation with nowhere to go is refused with 409 and a `reason`:
`only_account` or `no_room`, the same codes the activity report gives as
`fixed`. The rule is the same for every provider.

Code: `quota.Tracker.MoveTarget` (`internal/quota/move.go`), and
`withoutReleased` in `selector_soonest_reset.go`, which keeps the next pick
off the credential the conversation left.

## Keeping up with upstream

The branch is based on a release tag. To move to a newer one:

```bash
git fetch upstream --tags
git rebase <new-tag>
go build ./... && go test ./internal/quota/... ./internal/cachehealth/... \
  ./internal/api/... ./sdk/cliproxy/...
```

The fork touches few upstream files: route registration
(`internal/api/server_routes.go`, `server_management_v8.go`), strategy names
(`sdk/cliproxy/service_config.go`, `management/config_basic.go`), service
startup and KV shutdown (`sdk/cliproxy/service_lifecycle.go`, `kv_store.go`),
one line in model registration (`sdk/cliproxy/service_models.go`), log
masking, two small hooks on the Antigravity executor, and one switch in the
session-affinity selector (`sdk/cliproxy/auth/selector.go`: a config field
and two conditions that consult it).
