// The pool model behind the quota charts: how much weekly allowance a
// provider's accounts have left between them, how that moved, and where it is
// heading. Everything here is plain arithmetic on what the hub reports, so it
// runs in the browser and changing a control costs no request.

import { parseTime } from "./format";
import type {
  AccountHistory,
  BankedReset,
  HistoryPoint,
  QuotaAccount,
  QuotaReport,
  QuotaWindow,
  RankedAccount,
} from "./types";

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const WEEK = 7 * 24 * HOUR;
/** The hub's floor for a weekly window's reserve, used when it reports none. */
const DEFAULT_RESERVE = 2;
const PROJECTION_STEP = 15 * MINUTE;
/** A burn rate measured over less than this says nothing: providers report whole percents. */
const MIN_BURN_SPAN = HOUR;

/** A group of models that share limits. `models` is empty for "everything else". */
export type Family = { key: string; models: string[] };

/** A value that holds from `t` until the next step. */
export type Step = { t: number; v: number };

/** A point on a line drawn straight to the next one; two points at one `t` are a jump. */
export type Vertex = { t: number; v: number };

export type PoolEvent = { t: number; gain: number };

type Scoped = {
  models?: string[] | null;
  except_models?: string[] | null;
  also_models?: string[] | null;
};

/** Mirrors the hub's rule for which models a limit window covers. */
export function appliesTo(window: Scoped, model: string): boolean {
  const name = model.trim().toLowerCase();
  for (const fragment of window.except_models ?? []) {
    if (fragment && name.includes(fragment)) return false;
  }
  const models = window.models ?? [];
  if (models.length === 0) return true;
  return [...models, ...(window.also_models ?? [])].some(
    (fragment) => fragment !== "" && name.includes(fragment),
  );
}

/** Any fragment of a family selects its windows; the default family is the empty model. */
const probe = (family: Family) => family.models[0] ?? "";

export function familiesOf(report: QuotaReport, provider: string): Family[] {
  const families: Family[] = [];
  for (const routing of report.routing) {
    if (routing.provider !== provider) continue;
    const models = routing.models ?? [];
    families.push({ key: models.join(","), models });
  }
  return families.length > 0 ? families : [{ key: "", models: [] }];
}

export type PoolAccount = {
  authIndex: string;
  label: string;
  /** Used percent of the weekly limit that binds this family right now. */
  used: number;
  /** When that limit resets; null while its week has not started. */
  resetsAt: number | null;
  reserve: number;
  weekly: QuotaWindow[];
  session: QuotaWindow[];
  /** Plan size the owner set: 5 for a "5x" plan, 1 when unset. One percent of this account is worth this many pool points. */
  size: number;
  /** Every limit the account reports, whichever models it covers. */
  windows: QuotaWindow[];
  provider: string;
  /** Banked resets that refill one of this family's limits and are not spent. */
  banked: BankedReset[];
  /** Every unspent banked reset the account holds, whatever it refills. */
  allBanked: BankedReset[];
  /** What the owner can do when the account could not be read. */
  action: QuotaAccount["action"];
  rank: RankedAccount | undefined;
  error: string | undefined;
  usageAt: number | null;
};

const pending = (window: QuotaWindow, now: number) => {
  const reset = parseTime(window.resets_at);
  return reset === null || reset > now;
};

/** The accounts of one provider as they stand for one model family. */
export function poolAccounts(
  report: QuotaReport,
  provider: string,
  family: Family,
  now: number,
): PoolAccount[] {
  const model = probe(family);
  const order =
    report.routing.find(
      (routing) => routing.provider === provider && (routing.models ?? []).join(",") === family.key,
    )?.order ?? [];
  const accounts: PoolAccount[] = [];
  for (const account of report.accounts) {
    if (account.provider !== provider) continue;
    const windows = account.windows.filter((window) => appliesTo(window, model));
    const weekly = windows.filter((window) => window.kind === "weekly");
    const session = windows.filter((window) => window.kind === "session");
    let binding: QuotaWindow | undefined;
    for (const window of weekly) {
      if (!pending(window, now)) continue;
      if (!binding || window.used_percent > binding.used_percent) binding = window;
    }
    const ids = new Set(windows.map((window) => window.id));
    accounts.push({
      authIndex: account.auth_index,
      label: account.label,
      used: binding?.used_percent ?? 0,
      resetsAt: binding ? parseTime(binding.resets_at) : null,
      reserve: Math.max(binding?.reserve_percent ?? 0, DEFAULT_RESERVE),
      weekly,
      session,
      size: account.size && account.size > 0 ? account.size : 1,
      windows: account.windows,
      provider: account.provider,
      banked: account.banked_resets.filter(
        (reset) => reset.count > 0 && (reset.clears ?? []).some((id) => ids.has(id)),
      ),
      allBanked: account.banked_resets.filter((reset) => reset.count > 0),
      action: account.action,
      rank: order.find((entry) => entry.auth_index === account.auth_index),
      error: account.error,
      usageAt: parseTime(account.usage_at),
    });
  }
  return accounts.toSorted(
    (a, b) => (a.rank?.rank ?? 99) - (b.rank?.rank ?? 99) || a.label.localeCompare(b.label),
  );
}

/** One window's readings as steps, dropping to zero when its reset time passes unobserved. */
function windowSteps(points: HistoryPoint[], now: number): Step[] {
  const steps: Step[] = [];
  for (const [index, point] of points.entries()) {
    const t = point.t * 1000;
    steps.push({ t, v: point.u });
    const reset = (point.r ?? 0) * 1000;
    const next = points[index + 1];
    const until = next ? next.t * 1000 : now;
    if (reset > t && reset < until && point.u > 0) steps.push({ t: reset, v: 0 });
  }
  return steps;
}

export function valueAt(steps: Step[], t: number): number | null {
  let low = 0;
  let high = steps.length - 1;
  let found = -1;
  while (low <= high) {
    const mid = (low + high) >> 1;
    if ((steps[mid] as Step).t <= t) {
      found = mid;
      low = mid + 1;
    } else {
      high = mid - 1;
    }
  }
  return found < 0 ? null : (steps[found] as Step).v;
}

function breakpoints(series: Step[][]): number[] {
  const times = new Set<number>();
  for (const steps of series) for (const step of steps) times.add(step.t);
  return [...times].toSorted((a, b) => a - b);
}

/**
 * One account's used percent over time for a family: the fullest of its weekly
 * limits at each moment, ending with what the hub reports now.
 */
export function accountSeries(
  history: AccountHistory | undefined,
  account: PoolAccount,
  family: Family,
  now: number,
): Step[] {
  const model = probe(family);
  const windows = (history?.windows ?? [])
    .filter((window) => window.kind === "weekly" && appliesTo(window, model))
    .map((window) => windowSteps(window.points, now));
  const merged: Step[] = [];
  for (const t of breakpoints(windows)) {
    let highest: number | null = null;
    for (const steps of windows) {
      const value = valueAt(steps, t);
      if (value !== null && (highest === null || value > highest)) highest = value;
    }
    if (highest !== null && highest !== merged.at(-1)?.v) merged.push({ t, v: highest });
  }
  const last = merged.at(-1);
  const at = Math.min(account.usageAt ?? now, now);
  if (!last) merged.push({ t: at, v: account.used });
  else if (last.v !== account.used && at > last.t) merged.push({ t: at, v: account.used });
  return merged;
}

export type PoolPoint = { t: number; remaining: number; capacity: number };

/** What the accounts have left between them over time, with the moments a limit reset. */
export function poolSeries(
  series: Step[][],
  from: number,
  to: number,
  sizes: number[] = [],
): { points: PoolPoint[]; events: PoolEvent[] } {
  const points: PoolPoint[] = [];
  const events: PoolEvent[] = [];
  const times = breakpoints(series).filter((t) => t <= to);
  // Readings of different accounts arrive seconds apart. An account first read
  // within an hour of the earliest one is taken to have held that value from
  // the start, so the pool does not appear to climb as readings come in.
  const earliest = Math.min(...series.map((steps) => steps[0]?.t ?? Infinity));
  const read = (steps: Step[], t: number): number | null => {
    const value = valueAt(steps, t);
    if (value !== null) return value;
    const first = steps[0];
    return first && t >= earliest && first.t - earliest <= HOUR ? first.v : null;
  };
  const sample = (t: number): PoolPoint | null => {
    let remaining = 0;
    let known = 0;
    for (const [index, steps] of series.entries()) {
      const value = read(steps, t);
      if (value === null) continue;
      const size = sizes[index] ?? 1;
      remaining += size * (100 - value);
      known += size;
    }
    return known === 0 ? null : { t, remaining, capacity: known * 100 };
  };
  const first = times[0];
  if (first !== undefined && first < from) {
    const opening = sample(from);
    if (opening) points.push(opening);
  }
  for (const t of times) {
    if (t < from) continue;
    const point = sample(t);
    if (!point) continue;
    let gain = 0;
    for (const [index, steps] of series.entries()) {
      const before = read(steps, t - 1);
      const after = read(steps, t);
      if (before !== null && after !== null && after < before)
        gain += (sizes[index] ?? 1) * (before - after);
    }
    if (gain > 0) events.push({ t, gain });
    points.push(point);
  }
  return { points, events };
}

export type Burn = {
  /** Pool percent used per hour. */
  perHour: number;
  /** How much history the figure rests on; shorter than asked when history is young. */
  spanMs: number;
  /** False while there is too little history to measure a rate. */
  known: boolean;
};

/** How fast the pool emptied over the last `windowMs`, ignoring resets. */
export function burnRate(
  series: Step[][],
  now: number,
  windowMs: number,
  sizes: number[] = [],
): Burn {
  const start = now - windowMs;
  let used = 0;
  let earliest = now;
  for (const [index, steps] of series.entries()) {
    const size = sizes[index] ?? 1;
    const first = steps[0];
    if (!first) continue;
    earliest = Math.min(earliest, Math.max(first.t, start));
    let previous = valueAt(steps, start);
    for (const step of steps) {
      if (step.t <= start || step.t > now) continue;
      if (previous !== null && step.v > previous) used += size * (step.v - previous);
      previous = step.v;
    }
  }
  const spanMs = now - earliest;
  if (spanMs < MIN_BURN_SPAN) return { perHour: 0, spanMs, known: false };
  return { perHour: used / (spanMs / HOUR), spanMs, known: true };
}

/** Pool percent used per hour in fixed bins, for the drain-rate view. */
export function drainSeries(
  series: Step[][],
  from: number,
  now: number,
  sizes: number[] = [],
  binMs = HOUR,
): Vertex[] {
  const starts = series.map((steps) => steps[0]?.t ?? now);
  const begin = Math.max(from, Math.min(...starts, now));
  const out: Vertex[] = [];
  for (let binStart = Math.floor(begin / binMs) * binMs; binStart < now; binStart += binMs) {
    const binEnd = Math.min(binStart + binMs, now);
    let used = 0;
    for (const [index, steps] of series.entries()) {
      const size = sizes[index] ?? 1;
      let previous = valueAt(steps, binStart);
      for (const step of steps) {
        if (step.t <= binStart || step.t > binEnd) continue;
        if (previous !== null && step.v > previous) used += size * (step.v - previous);
        previous = step.v;
      }
    }
    out.push({ t: binStart, v: used / (binMs / HOUR) });
  }
  return out;
}

/**
 * A short limit, such as a 5-hour one, as the projection carries it. It holds
 * no allowance of its own: work on the account fills it alongside the weekly
 * limit, and while it is full the account takes nothing.
 */
export type ShortLimit = {
  used: number;
  /** When it refills; null while its clock has not started. */
  resetsAt: number | null;
  reserve: number;
  /** Points of this limit that one point of the account's weekly limit costs. 0 while history is too thin to say. */
  perWeekly: number;
  /** How long it runs from first use to refill. */
  length: number;
};

const SHORT_LENGTH = 5 * HOUR;
/** A cost measured on less than half a short limit's worth of use is noise. */
const MIN_SHORT_RISE = 50;
/** Readings of one short window give reset times this close together. */
const SAME_WINDOW = 10 * MINUTE;

type ShortMeasure = { short: number; weekly: number; length: number };

/** What the rises of one short limit cost the account's weekly limit, over the kept history. */
function measureShort(points: HistoryPoint[], weekly: Step[]): ShortMeasure {
  const measure: ShortMeasure = { short: 0, weekly: 0, length: 0 };
  for (const [index, point] of points.entries()) {
    const t = point.t * 1000;
    const reset = (point.r ?? 0) * 1000;
    if (reset > t) measure.length = Math.max(measure.length, reset - t);
    const next = points[index + 1];
    if (!next || next.u <= point.u) continue;
    // A rise from one window into the next is not one window's use.
    if (reset > t && Math.abs((next.r ?? 0) * 1000 - reset) > SAME_WINDOW) continue;
    const before = valueAt(weekly, t);
    const after = valueAt(weekly, next.t * 1000);
    if (before === null || after === null || after < before) continue;
    measure.short += next.u - point.u;
    measure.weekly += after - before;
  }
  return measure;
}

/**
 * Each account's short limits for a family, with what they cost measured from
 * history. An account with too little use of its own takes the figure of the
 * provider's other accounts of its size. Lists line up with `pool`.
 */
export function shortLimits(
  pool: PoolAccount[],
  series: Step[][],
  history: Map<string, AccountHistory>,
  now: number,
): ShortLimit[][] {
  const own = new Map<string, ShortMeasure>();
  const shared = new Map<string, ShortMeasure>();
  for (const [index, account] of pool.entries()) {
    for (const window of history.get(account.authIndex)?.windows ?? []) {
      if (window.kind !== "session") continue;
      const measure = measureShort(window.points, series[index] ?? []);
      own.set(`${account.authIndex}|${window.id}`, measure);
      const key = `${account.size}|${window.id}`;
      const sum = shared.get(key) ?? { short: 0, weekly: 0, length: 0 };
      shared.set(key, {
        short: sum.short + measure.short,
        weekly: sum.weekly + measure.weekly,
        length: Math.max(sum.length, measure.length),
      });
    }
  }
  const cost = (measure: ShortMeasure | undefined) =>
    measure && measure.short >= MIN_SHORT_RISE && measure.weekly > 0
      ? measure.short / measure.weekly
      : 0;
  return pool.map((account) =>
    account.session.map((window) => {
      const mine = own.get(`${account.authIndex}|${window.id}`);
      const others = shared.get(`${account.size}|${window.id}`);
      const reset = parseTime(window.resets_at);
      const running = reset !== null && reset > now;
      // The first reading of a window comes a few minutes into it.
      const length = Math.round((others?.length ?? 0) / (30 * MINUTE)) * 30 * MINUTE;
      return {
        used: running || reset === null ? window.used_percent : 0,
        resetsAt: running ? reset : null,
        reserve: window.reserve_percent ?? 0,
        perWeekly: cost(mine) || cost(others),
        length: length > 0 ? length : SHORT_LENGTH,
      };
    }),
  );
}

export type Projection = {
  /** Pool percent left from now on. */
  line: Vertex[];
  /** Each account's percent left from now on, by auth index. */
  accounts: Record<string, Vertex[]>;
  events: PoolEvent[];
  firstEmpty: { t: number; authIndex: string } | null;
  /** When no account has room above its reserve and work starts eating into reserves. */
  reserveReached: number | null;
  /** When every account is out at once; null when that does not happen in the span. */
  poolEmpty: number | null;
  /** Stretches when allowance is left but every account that has it waits on a short limit. `until` is null when one runs past the span. */
  stalls: { t: number; until: number | null }[];
  nextReset: { t: number; gain: number; authIndex: string } | null;
};

type Simulated = {
  authIndex: string;
  used: number;
  resetsAt: number | null;
  deadline: number | null;
  reserve: number;
  size: number;
  short: ShortLimit[];
};

const NONE = 1e-9;

/** Weekly points an account's short limits leave it, down to their reserves or to nothing. */
function shortRoom(account: Simulated, keepReserve: boolean): number {
  let room = Infinity;
  for (const limit of account.short) {
    const left = 100 - (keepReserve ? limit.reserve : 0) - limit.used;
    if (left <= NONE) return 0;
    if (limit.perWeekly > 0) room = Math.min(room, left / limit.perWeekly);
  }
  return room;
}

/** The earliest moment an account's unused allowance would be lost, as the hub ranks it. */
function deadlineOf(account: PoolAccount, now: number): number | null {
  // The hub has already ranked this account; its deadline is the one to follow.
  const ranked = parseTime(account.rank?.deadline);
  if (ranked !== null && ranked > now) return ranked;
  let deadline = account.resetsAt;
  for (const reset of account.banked) {
    const expires = parseTime(reset.expires_at);
    if (expires === null || expires <= now || !(reset.usable || reset.requires_limit)) continue;
    if (deadline === null || expires < deadline) deadline = expires;
  }
  return deadline;
}

/** The account the hub would give a new conversation: soonest deadline with room, then the nearly full. */
function pick(
  accounts: Simulated[],
): { account: Simulated; room: number; intoReserve: boolean } | null {
  let best: Simulated | null = null;
  let room = 0;
  for (const account of accounts) {
    const free = Math.min(100 - account.reserve - account.used, shortRoom(account, true));
    if (free <= NONE) continue;
    if (!best || (account.deadline ?? Infinity) < (best.deadline ?? Infinity)) {
      best = account;
      room = free;
    }
  }
  if (best) return { account: best, room, intoReserve: false };
  for (const account of accounts) {
    const free = Math.min(100 - account.used, shortRoom(account, false));
    if (free <= NONE) continue;
    if (!best || account.used < best.used) {
      best = account;
      room = free;
    }
  }
  // An account passed over for its short limit's reserve may still be above its weekly one.
  return best ? { account: best, room, intoReserve: best.used >= 100 - best.reserve - NONE } : null;
}

/**
 * Carries the pool forward at a steady rate. Work goes where the hub would
 * send it, each limit refills at its reset time, and banked resets are left
 * alone because redeeming one is your call. `limits` are each account's short
 * limits, in the order of `pool`: an account whose short limit is full takes
 * nothing until it refills, and work that finds no account is not done.
 */
export function project(
  pool: PoolAccount[],
  perHour: number,
  now: number,
  until: number,
  limits: ShortLimit[][] = [],
): Projection {
  const accounts: Simulated[] = pool.map((account, index) => ({
    authIndex: account.authIndex,
    used: account.used,
    resetsAt: account.resetsAt,
    deadline: deadlineOf(account, now),
    reserve: account.reserve,
    size: account.size,
    short: (limits[index] ?? []).map((limit) => ({ ...limit })),
  }));
  const remaining = () =>
    accounts.reduce((sum, account) => sum + account.size * (100 - account.used), 0);
  const projection: Projection = {
    line: [],
    accounts: {},
    events: [],
    firstEmpty: null,
    reserveReached: null,
    poolEmpty: null,
    stalls: [],
    nextReset: null,
  };
  const mark = (t: number) => {
    projection.line.push({ t, v: remaining() });
    for (const account of accounts)
      (projection.accounts[account.authIndex] ??= []).push({ t, v: 100 - account.used });
  };
  mark(now);
  let t = now;
  let stall: Projection["stalls"][number] | null = null;
  while (t < until) {
    let next = Math.min(t + PROJECTION_STEP, until);
    for (const account of accounts) {
      for (const at of [account.resetsAt, ...account.short.map((limit) => limit.resetsAt)])
        if (at !== null && at > t && at < next) next = at;
    }
    const asked = perHour * ((next - t) / HOUR);
    let demand = asked;
    while (demand > NONE) {
      const choice = pick(accounts);
      if (!choice) {
        if (accounts.every((account) => account.used >= 100 - NONE)) projection.poolEmpty ??= t;
        else if (!stall) {
          // It begins where the step's work stopped being taken.
          stall = { t: t + (1 - demand / asked) * (next - t), until: null };
          projection.stalls.push(stall);
        }
        break;
      }
      if (stall) {
        stall.until = t;
        stall = null;
      }
      if (choice.intoReserve) projection.reserveReached ??= t;
      // Demand and room are in pool points; an account fills at 1/size of that.
      const take = Math.min(demand, choice.room * choice.account.size);
      const spent = take / choice.account.size;
      choice.account.used += spent;
      demand -= take;
      for (const limit of choice.account.short) {
        if (limit.perWeekly <= 0) continue;
        limit.used = Math.min(100, limit.used + spent * limit.perWeekly);
        // An unused short limit starts its clock when it is first used.
        limit.resetsAt ??= t + limit.length;
      }
      if (choice.account.resetsAt === null) {
        // An unused limit starts its week when it is first used.
        choice.account.resetsAt = t + WEEK;
        choice.account.deadline ??= choice.account.resetsAt;
      }
      if (choice.account.used >= 100 - 1e-9) {
        choice.account.used = 100;
        projection.firstEmpty ??= { t: next, authIndex: choice.account.authIndex };
      }
    }
    t = next;
    mark(t);
    for (const account of accounts) {
      for (const limit of account.short) {
        if (limit.resetsAt === null || limit.resetsAt > t) continue;
        limit.used = 0;
        limit.resetsAt = null;
      }
    }
    let gain = 0;
    for (const account of accounts) {
      if (account.resetsAt === null || account.resetsAt > t) continue;
      if (account.used > 0) {
        projection.nextReset ??= {
          t,
          gain: account.used * account.size,
          authIndex: account.authIndex,
        };
        gain += account.used * account.size;
      }
      account.used = 0;
      account.resetsAt += WEEK;
      account.deadline = account.resetsAt;
    }
    if (gain > 0) {
      projection.events.push({ t, gain });
      mark(t);
    }
  }
  return projection;
}

/** Indexes history by account so each account's series is one lookup. */
export function historyByAccount(
  accounts: AccountHistory[] | undefined,
): Map<string, AccountHistory> {
  return new Map((accounts ?? []).map((account) => [account.auth_index, account]));
}

export function providersOf(report: QuotaReport): { provider: string; accounts: QuotaAccount[] }[] {
  const groups = new Map<string, QuotaAccount[]>();
  for (const account of report.accounts) {
    const group = groups.get(account.provider);
    if (group) group.push(account);
    else groups.set(account.provider, [account]);
  }
  return [...groups].map(([provider, accounts]) => ({ provider, accounts }));
}

/**
 * The limit with the least left on it, which is the one that will stop an
 * account first. A limit whose reset time has passed counts as full again.
 * Null when the account reports no limits.
 */
export function tightestWindow(
  windows: QuotaWindow[],
  now: number,
): { window: QuotaWindow; left: number } | null {
  let tightest: { window: QuotaWindow; left: number } | null = null;
  for (const window of windows) {
    const reset = window.resets_at ? Date.parse(window.resets_at) : Number.NaN;
    const used = reset <= now ? 0 : Math.max(0, Math.min(100, window.used_percent));
    const left = 100 - used;
    if (tightest === null || left < tightest.left) tightest = { window, left };
  }
  return tightest;
}
