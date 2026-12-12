import type { UsageAccount, UsageFigures } from "./types";

/** What the Usage page counts in: list-price dollars, or tokens. */
export type UsageMode = "cost" | "tokens";

/** The ways a token is charged, in the order they are shown. */
export const USAGE_KINDS = ["input", "cache_read", "cache_write", "output"] as const;
export type UsageKind = (typeof USAGE_KINDS)[number];

export const KIND_LABELS: Record<UsageKind, string> = {
  input: "Input",
  cache_read: "Cache read",
  cache_write: "Cache write",
  output: "Output",
};

/** The figures a mode is about. */
export function amounts(figures: UsageFigures, mode: UsageMode) {
  return mode === "cost" ? figures.cost : figures.tokens;
}

/** Use that has tokens and no price at all: it cannot be ranked by cost. */
export function unpriced(figures: UsageFigures): boolean {
  return figures.cost.total === 0 && figures.tokens.total > 0 && (figures.unpriced_tokens ?? 0) > 0;
}

/** 48× above ten, 2.4× below. */
export function multiple(value: number): string {
  return `${value >= 10 ? Math.round(value) : value.toFixed(1)}×`;
}

/** How many times over an account's use covered its price; null when it has no price above nothing. */
export function accountReturn(account: UsageAccount): number | null {
  if (!account.plan_cost || account.plan_cost <= 0) return null;
  return account.cost.total / account.plan_cost;
}

/** The return of every account with a price above nothing, taken together. */
export function pooledReturn(accounts: UsageAccount[]): {
  value: number;
  plans: number;
  ratio: number;
  estimated: boolean;
  counted: number;
} | null {
  const priced = accounts.filter((account) => accountReturn(account) !== null);
  if (priced.length === 0) return null;
  const value = priced.reduce((sum, account) => sum + account.cost.total, 0);
  const plans = priced.reduce((sum, account) => sum + (account.plan_cost ?? 0), 0);
  return {
    value,
    plans,
    ratio: value / plans,
    estimated: priced.some((account) => account.estimated),
    counted: priced.length,
  };
}

/** Rows under this share of the total are folded away when there are a few of them. */
const SMALL_SHARE = 0.01;

/**
 * Sorts rows largest first in the mode, and sets the small ones aside to be
 * folded into one line. In cost mode, rows with no price are set aside too:
 * they have no cost to rank by.
 */
export function foldRows<T extends UsageFigures>(
  rows: T[],
  total: number,
  mode: UsageMode,
): { shown: T[]; folded: T[]; unranked: T[] } {
  const size = (row: T) => amounts(row, mode).total;
  const unranked = mode === "cost" ? rows.filter(unpriced) : [];
  const ranked = rows
    .filter((row) => !unranked.includes(row))
    .toSorted((a, b) => size(b) - size(a) || b.tokens.total - a.tokens.total);
  const small = ranked.filter((row) => total > 0 && size(row) / total < SMALL_SHARE);
  if (small.length < 2) return { shown: ranked, folded: [], unranked };
  return { shown: ranked.filter((row) => !small.includes(row)), folded: small, unranked };
}

/** Several rows' figures added up. */
export function sumFigures(rows: UsageFigures[]): UsageFigures {
  const zero = () => ({ input: 0, cache_read: 0, cache_write: 0, output: 0, total: 0 });
  const out: UsageFigures = { requests: 0, tokens: zero(), cost: zero(), cache_savings: 0 };
  let none = 0;
  let guessed = 0;
  for (const row of rows) {
    out.requests += row.requests;
    for (const kind of [...USAGE_KINDS, "total"] as const) {
      out.tokens[kind] += row.tokens[kind];
      out.cost[kind] += row.cost[kind];
    }
    out.cache_savings += row.cache_savings;
    none += row.unpriced_tokens ?? 0;
    guessed += row.estimated_cost ?? 0;
  }
  return {
    ...out,
    ...(none > 0 ? { unpriced_tokens: none } : {}),
    ...(guessed > 0 ? { estimated_cost: guessed } : {}),
  };
}

/** Round steps for an axis that starts at nothing: 0, 500, 1000 for a peak of 944. */
export function axisTicks(peak: number): number[] {
  if (!(peak > 0)) return [0];
  const rough = peak / 3;
  const power = 10 ** Math.floor(Math.log10(rough));
  const step = [1, 2, 2.5, 5, 10].map((m) => m * power).find((s) => s >= rough) ?? 10 * power;
  const ticks: number[] = [];
  for (let value = 0; value < peak + step; value += step) ticks.push(value);
  return ticks;
}
