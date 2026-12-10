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
usage current at no extra upstream cost. Claude has both; Antigravity has a
source.

Reads are demand-driven. A credential is read when a new session is routed or
the report is requested, at most once per 5 minutes (30 minutes while live
usage is flowing), counting failed attempts. An idle proxy reads nothing.
State is kept in the KV store for 24 hours, so a restart shortly after a read
makes no upstream call.

Nothing depends on plan names. A credential without a session window has no
session rule. For one that has it, the share kept free before new sessions
avoid it follows the window's measured fill rate: room for 20 minutes of work
at the recent pace, between 5% and 50%.

### `soonest-reset` routing strategy

```yaml
routing:
  strategy: "soonest-reset"
  session-affinity: true
```

New sessions go to the credential whose unused quota would be lost soonest:
the earliest weekly window reset for the requested model, or a banked reset
expiring unredeemed if that comes first. Ties fall back to the next deadline.
Exhausted credentials and those inside their session reserve go last.
Credentials without fresh data are rotated evenly.

It runs as the session-affinity fallback, so bound sessions keep their
credential. After a restart, when bindings are gone, a session seen within
the last hour goes back to the credential that served it (from the cache
tallies below), unless that credential is exhausted.

Code: `sdk/cliproxy/auth/selector_soonest_reset.go`.

### Cache health

`internal/cachehealth` is a usage plugin. From the canonical token breakdown it
tallies, per credential and per conversation, how much input was read from
cache, written to it, or sent uncached. A turn that should have read its
previous prompt and did not is classified as an account change, an idle gap or
unexplained. Compactions and side requests on another model are not counted.

Tallies live in the KV store: one value per UTC day (90-day TTL) and the 200
most recent conversations (7-day TTL), written every 15 minutes when changed
and on shutdown.

## Management API

Both endpoints need the management key and are read-only. The proxy never
redeems a banked reset.

### `GET /v8/management/routing/quota`

Query: `model` (rank for this model's limits), `refresh=true` (read every
credential first).

| Field | Meaning |
|---|---|
| `strategy` | Active routing strategy. |
| `min_refresh_interval_seconds` | Shortest gap between two reads of one credential. |
| `accounts[]` | `auth_index`, `provider`, `label`, `plan`, `checked_at` (last full read), `usage_at` (last usage figures), `error`. |
| `accounts[].windows[]` | `id`, `kind`, `label`, `models`, `except_models`, `used_percent`, `resets_at`; session windows add `burn_percent_per_minute` and `reserve_percent`. |
| `accounts[].banked_resets[]` | `id`, `label`, `clears` (window IDs), `count`, `expires_at`, `usable`, `requires_limit`, `unavailable_reason`. |
| `routing[]` | Per `provider`, `order[]` of `rank`, `auth_index`, `label`, `deadline`, `basis`, `basis_id`, `blocked`. |
| `recommendations[]` | One per banked reset: `action`, `reason`, `message`, `urgency`, `expires_at`, `redeem_by`, `refills[]`. |

`basis` is one of `window_reset`, `banked_reset_expiry`, `no_deadline`,
`exhausted`, `near_limit`, `unknown`.

`action` is one of `redeem_now` (a limit is used up on every account of the
provider), `redeem_before_expiry`, `let_expire` (nothing to refill) or `hold`.
`urgency` is `urgent`, `soon` or `none`.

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
| `findings[]` | `severity`, `code`, `message`, and `session_id` or `auth_index`. |

Token totals carry `requests`, `input_tokens`, `uncached_tokens`,
`cache_read_tokens`, `cache_write_tokens`, `output_tokens` and `hit_rate`
(cache reads as a share of input, 0 to 1).

`verdict` is `healthy`, `moved` or `rewriting`. `rewriting` needs two or more
unexplained cold turns and is only given for providers that report cache
writes. `cache_reporting` is `read_write`, `read_only` or `none`.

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
log masking, and two small hooks on the Antigravity executor.
