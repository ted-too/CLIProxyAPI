import { unrecovered } from "./activity";
import type { Problem, ProviderModel, ProviderReport } from "./types";

const HOUR = 3_600_000;
/** How long a model that appeared on an account's list is called new. */
const NEW_FOR = 14 * 24 * HOUR;

/**
 * What sets a model apart in a provider's list:
 * - "new": its accounts began listing it in the last two weeks.
 * - "only": one account of several serves it.
 * - "unlisted": the provider's accounts say what they have, and none says this.
 */
export type ModelMark = "new" | "only" | "unlisted";

export function modelMark(
  model: ProviderModel,
  provider: ProviderReport,
  now: number,
): ModelMark | null {
  if (model.first_seen && now - model.first_seen * 1000 < NEW_FOR) return "new";
  if (provider.accounts > 1 && model.accounts.length === 1) return "only";
  // While an account has not answered, a model it may yet list is not unlisted.
  const allRead = provider.lists_models && (provider.models_unread ?? []).length === 0;
  if (allRead && !model.reported) return "unlisted";
  return null;
}

const ORDER: Record<ModelMark, number> = { new: 0, only: 1, unlisted: 3 };

/** A provider's models, the ones worth noticing first and the ones nobody lists last. */
export function sortedModels(provider: ProviderReport, now: number): ProviderModel[] {
  const rank = (model: ProviderModel) => {
    const mark = modelMark(model, provider, now);
    return mark ? ORDER[mark] : 2;
  };
  // The hub's own order, newest first, is kept within a rank.
  return provider.models
    .map((model, index) => ({ model, index, rank: rank(model) }))
    .toSorted((a, b) => a.rank - b.rank || a.index - b.index)
    .map((entry) => entry.model);
}

/** Models that appeared lately: the ones named while the list is closed. */
export function newModels(provider: ProviderReport, now: number): ProviderModel[] {
  return provider.models.filter((model) => modelMark(model, provider, now) === "new");
}

/** Something wrong with a provider, for a pill in its header. */
export type ProviderIssue =
  | { kind: "limits" }
  | { kind: "models"; accounts: string[] }
  | { kind: "failing"; problem: string; count: number };

/**
 * What is wrong with a provider right now. Empty when nothing is.
 * `read` are the accounts whose limits the hub has read: one of those with
 * no model list is a read that keeps failing, not one still to come.
 */
export function providerIssues(
  provider: ProviderReport,
  problems: Problem[],
  read: Set<string>,
  now: number,
): ProviderIssue[] {
  const issues: ProviderIssue[] = [];
  if (!provider.reads_limits) issues.push({ kind: "limits" });
  const unlisted = (provider.models_unread ?? []).filter((account) => read.has(account));
  if (provider.lists_models && unlisted.length > 0)
    issues.push({ kind: "models", accounts: unlisted });
  const failing = new Map<string, number>();
  for (const problem of problems) {
    if (problem.provider !== provider.provider || problem.kind === "moved") continue;
    // A bad request says nothing about the provider.
    if (problem.kind === "request" || now - Date.parse(problem.last_at) > HOUR) continue;
    const left = unrecovered(problem);
    if (left > 0) failing.set(problem.kind, (failing.get(problem.kind) ?? 0) + left);
  }
  for (const [problem, count] of [...failing].toSorted((a, b) => b[1] - a[1]))
    issues.push({ kind: "failing", problem, count });
  return issues;
}

/** Models clients asked for in the last hour that no account offers, most recent first. */
export function unknownModels(problems: Problem[], now: number): string[] {
  const seen = new Set<string>();
  for (const problem of problems.toSorted(
    (a, b) => Date.parse(b.last_at) - Date.parse(a.last_at),
  )) {
    if (problem.kind !== "unknown_model" || !problem.model) continue;
    if (now - Date.parse(problem.last_at) > HOUR || unrecovered(problem) === 0) continue;
    seen.add(problem.model);
  }
  return [...seen];
}

/** A context window in as few characters as it takes: "272K", "1M". */
export function contextSize(tokens: number | undefined): string {
  if (!tokens) return "";
  if (tokens >= 1_000_000) return `${Math.round(tokens / 100_000) / 10}M`;
  return `${Math.round(tokens / 1000)}K`;
}
