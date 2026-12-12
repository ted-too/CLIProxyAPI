// Shapes of the hub's management API, as documented in HOMELAB.md.

export type QuotaWindow = {
  id: string;
  kind: "session" | "weekly";
  label: string;
  models?: string[];
  except_models?: string[];
  /** Models the limit covers beyond those it names, read from the provider's responses. */
  also_models?: string[];
  /** How fast a weekly limit filled over the last day, in percent per hour. */
  pace_percent_per_hour?: number;
  /** Where its usage will stand at its reset at that pace; 100 or more means it is used up first. */
  heading_percent?: number;
  /** A conversation was sent to start this limit's clock and the provider has not shown it yet. */
  starting?: boolean;
  used_percent: number;
  resets_at?: string;
  burn_percent_per_minute?: number;
  reserve_percent?: number;
  /** Auth index of the account whose measured pace sized this reserve, when it was not its own. */
  pace_from?: string;
  /** Set while part of the limit is kept for conversations on models no other account can serve. */
  hold?: QuotaHold;
};

/** The share of a limit an account keeps for work only it can do. */
export type QuotaHold = {
  percent: number;
  /** The exclusive models with a live conversation. */
  models: string[];
  conversations: number;
  /** When the hold lapses if those conversations stay quiet. */
  until: string;
};

export type BankedReset = {
  id: string;
  label: string;
  clears: string[] | null;
  count: number;
  expires_at?: string;
  usable: boolean;
  requires_limit: boolean;
  unavailable_reason?: string;
};

export type QuotaAccount = {
  auth_index: string;
  provider: string;
  label: string;
  plan?: string;
  /** Plan size the owner set: 5 for a "5x" plan; 1 when unset. */
  size?: number;
  /** Whether the owner set the size; routing only uses sizes that were set. */
  size_set?: boolean;
  /** Tokens it has taken to move the weekly limit one percent, once enough was observed. */
  measured?: { tokens_per_percent: number; percent: number };
  checked_at: string;
  usage_at: string;
  error?: string;
  /** What the owner can do about `error`, when the provider said. */
  action?: { kind: "verify_account" | string; message: string; url?: string };
  windows: QuotaWindow[];
  banked_resets: BankedReset[];
  /** Model IDs the account itself reports, when its provider lets it. */
  models?: string[];
  /** Those among them that no other account can serve. */
  exclusive_models?: string[];
  /** When the account stops for good: the owner's date, else the provider's when it will not renew. */
  ends_at?: string;
  /** The owner set ends_at. */
  ends_set?: boolean;
  /** What the provider says about billing: the next renewal, and whether this period is free. */
  subscription?: { renews_at?: string; ends_at?: string; free_until?: string };
  /** What the owner pays for it a month, in US dollars. Zero is a free account; absent, not said. */
  monthly_cost?: number;
};

export type RoutingBasis =
  | "window_reset"
  | "account_ends"
  | "banked_reset_expiry"
  | "no_deadline"
  | "exhausted"
  | "near_limit"
  | "held"
  | "unstarted"
  | "on_pace"
  | "unknown";

export type RankedAccount = {
  rank: number;
  auth_index: string;
  label: string;
  deadline?: string;
  basis: RoutingBasis;
  basis_id?: string;
  blocked: boolean;
};

export type ProviderRouting = {
  provider: string;
  models?: string[];
  order: RankedAccount[];
};

export type Recommendation = {
  auth_index: string;
  provider: string;
  label: string;
  reset_id: string;
  reset_label: string;
  count: number;
  action: "redeem_now" | "redeem_before_expiry" | "let_expire" | "hold";
  reason: string;
  message: string;
  urgency: "urgent" | "soon" | "none";
  expires_at?: string;
  redeem_by?: string;
  refills: { window_id: string; label: string; used_percent: number }[];
};

export type QuotaReport = {
  generated_at: string;
  strategy: string;
  min_refresh_interval_seconds: number;
  accounts: QuotaAccount[];
  routing: ProviderRouting[];
  recommendations: Recommendation[];
};

/** One reading: `t` and `r` (the window's reset time, 0 or absent while unknown) in Unix seconds. */
export type HistoryPoint = { t: number; u: number; r?: number };

export type WindowHistory = {
  id: string;
  kind?: "session" | "weekly";
  label?: string;
  models?: string[];
  except_models?: string[];
  points: HistoryPoint[];
  /** The weeks that finished inside the report: when each reset (`t`, Unix seconds) and the percent used when last read before it (`u`). */
  ended?: { t: number; u: number }[];
};

export type AccountHistory = {
  auth_index: string;
  provider: string;
  label: string;
  windows: WindowHistory[];
};

export type QuotaHistory = {
  from: string;
  to: string;
  persisted: boolean;
  accounts: AccountHistory[];
};

export type CacheTally = {
  requests: number;
  input_tokens: number;
  uncached_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  output_tokens: number;
  hit_rate: number;
};

export type CacheDay = CacheTally & { date: string; moves: number; resent_tokens: number };

export type CacheAccount = {
  auth_index: string;
  provider: string;
  label: string;
  total: CacheTally;
  last_hour?: CacheTally;
  days: CacheDay[] | null;
};

export type CacheConversation = {
  session_id: string;
  provider: string;
  models: string[] | null;
  accounts: string[] | null;
  started_at: string;
  last_at: string;
  moves: number;
  resent_tokens: number;
  compactions: number;
  cold_requests: { account_changed: number; idle_gap: number; unexplained: number };
  cache_reporting?: string;
  verdict: "healthy" | "moved" | "rewriting" | string;
  total: CacheTally;
};

export type CacheFinding = {
  code: string;
  severity?: string;
  message: string;
  auth_index?: string;
  session_id?: string;
};

/** How long one model's prompts stay cached, as the hub has learned it. */
export type CacheLifetime = {
  provider: string;
  model: string;
  /** The pause past which a conversation comes back cold. Only means something when known. */
  seconds: number;
  known: boolean;
  /** Cache-write tokens by the lifetime, in seconds, the provider named for them. */
  written_seconds?: Record<string, number> | null;
};

export type CacheReport = {
  generated_at: string;
  from_date: string;
  to_date: string;
  persisted: boolean;
  total: CacheTally;
  moves: number;
  resent_tokens: number;
  accounts: CacheAccount[];
  /** The same tally per model, largest input first. */
  models?: { provider: string; model: string; total: CacheTally }[] | null;
  conversations: CacheConversation[];
  findings: CacheFinding[] | null;
  cache_lifetimes?: CacheLifetime[] | null;
};

export type Credential = {
  id: string;
  auth_index: string;
  name: string;
  provider?: string;
  type?: string;
  label?: string;
  email?: string;
  account?: string;
  account_type?: string;
  status?: string;
  status_message?: string;
  disabled?: boolean;
  unavailable?: boolean;
  quota_blocked?: boolean;
  requires_sign_in?: boolean;
  access_token_expires_at?: string;
  created_at?: string;
  updated_at?: string;
  success?: number;
  failed?: number;
  cooldowns?: { model?: string; until?: string; reason?: string }[] | null;
};

export type CredentialList = { files: Credential[]; observed_at?: string };

/** A conversation that made a request recently. */
export type LiveConversation = {
  session_id: string;
  provider: string;
  /** The model that carries it, and the account that last served that model. */
  model: string;
  auth_index: string;
  /** The size of its latest prompt: what a move to another account sends again uncached. */
  prompt_tokens?: number;
  /** How long that prompt stays cached after a request, in seconds, when the hub knows. */
  cache_seconds?: number;
  /** The conversation it was started from, when it is a side conversation such as a subagent's. */
  parent_session_id?: string;
  /** Set when the hub can see which account routing holds it on: where its next request goes. Unset does not mean it is free. */
  bound: boolean;
  bound_auth_index?: string;
  /** The account a move would send it to, by the hub's routing order. */
  move_to?: string;
  /** Why it cannot be moved, when it cannot: no other account has its model, or none of those has quota left. */
  fixed?: "only_account" | "no_room" | (string & {});
  started_at: string;
  last_at: string;
  moves: number;
  /** Input sent uncached because of those moves. */
  resent_tokens?: number;
  /** How its cache is doing: rewriting means it keeps writing its prompt to cache without reading it back. */
  verdict?: "healthy" | "moved" | "rewriting" | string;
  /** Turns that should have read their previous prompt from cache and did not, by cause. */
  cold_requests?: { account_changed: number; idle_gap: number; unexplained: number };
  total: CacheTally;
};

export type ProblemKind =
  | "rate_limited"
  | "auth"
  | "overloaded"
  | "upstream"
  | "request"
  | "truncated"
  | "network"
  | "moved"
  | "unknown_model";

/** One line of what went wrong: tries that failed the same way, or a conversation that changed account. */
export type Problem = {
  at: string;
  last_at: string;
  kind: ProblemKind | string;
  count: number;
  /** How many of those tries belonged to a request that then went through. */
  recovered: number;
  provider: string;
  model?: string;
  /** The account it happened on; for a move, the one the conversation went to. */
  auth_index: string;
  from_auth_index?: string;
  session_id?: string;
  status?: number;
  /** The provider's own words; for a move, those of the failure before it. */
  message?: string;
  /** For a move: the kind of failure that came before it, when one was seen. */
  cause?: ProblemKind | string;
};

/** One model the hub offers through a provider's accounts. */
export type ProviderModel = {
  id: string;
  display_name?: string;
  context_length?: number;
  reasoning?: string[] | null;
  /** The accounts that serve it. */
  accounts: string[];
  /** An account listed it itself. */
  reported: boolean;
  /** The hub's built-in catalogue has it. */
  in_catalogue: boolean;
  /** When its accounts began listing it, in Unix seconds. Unset when it was there from the first read. */
  first_seen?: number;
};

/** What the hub can do with one provider, and the models it offers through it. */
export type ProviderReport = {
  provider: string;
  /** Enabled accounts. */
  accounts: number;
  /** Whether the hub can read this provider's limits at all. */
  reads_limits: boolean;
  /** Whether its accounts can say which models they have. */
  lists_models: boolean;
  /** The oldest of its accounts' model lists. */
  models_read_at?: string;
  /** Accounts that have not given a model list. */
  models_unread?: string[] | null;
  models: ProviderModel[];
};

export type ProvidersReport = { generated_at: string; providers: ProviderReport[] };

export type ActivityReport = {
  generated_at: string;
  window_minutes: number;
  window_hours: number;
  conversations: LiveConversation[];
  problems: Problem[];
  /** By kind, the tries of the last ten minutes that were not seen to go through afterwards. */
  failing?: Record<string, number> | null;
};

/** Token counts by how they are charged. `input` is what was sent uncached. */
export type UsageTokens = {
  input: number;
  cache_read: number;
  cache_write: number;
  output: number;
  total: number;
};

/** What a set of requests used, and what that would have cost at list prices in US dollars. */
export type UsageFigures = {
  requests: number;
  tokens: UsageTokens;
  cost: UsageTokens;
  /** How much more the cache reads would have cost as plain input. */
  cache_savings: number;
  /** Tokens of models nobody has a price for: counted, at no cost. */
  unpriced_tokens?: number;
  /** The part of the cost that is use with no model on record, valued at its provider's average. */
  estimated_cost?: number;
};

/** A model's prices in US dollars a million tokens. */
export type ModelPrice = {
  input: number;
  output: number;
  /** Left out, a cache price is the input price. */
  cache_read?: number;
  cache_write?: number;
};

export type UsageProvider = UsageFigures & { provider: string };
export type UsageDay = UsageFigures & { date: string; providers: UsageProvider[] };
export type UsageModel = UsageFigures & {
  provider: string;
  /** Empty for use from before tallies were kept by model. */
  model: string;
  priced: boolean;
  /** The owner's price, when that is the one the model is valued at. */
  own_price?: Required<ModelPrice>;
};
export type UsageAccount = UsageFigures & {
  auth_index: string;
  provider: string;
  label: string;
  /** Part of the cost is priced at the provider's mix of models, not the account's own. */
  estimated?: boolean;
  monthly_cost?: number;
  /** The monthly price over plan_days. */
  plan_cost?: number;
  /** Days the price is set against: from first use to the range's end, less days nothing could be priced. */
  plan_days: number;
  first_date: string;
};

export type UsageReport = {
  generated_at: string;
  from_date: string;
  to_date: string;
  prices: { source: string; fetched_at?: string; error?: string };
  total: UsageFigures;
  days: UsageDay[];
  providers: UsageProvider[];
  models: UsageModel[];
  accounts: UsageAccount[];
};
