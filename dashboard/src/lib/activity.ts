import { appliesTo } from "./pool";
import type { Problem, QuotaReport, RankedAccount } from "./types";

const MINUTE = 60_000;

/** A conversation counts as active while its latest request ended this recently. */
export const ACTIVE_MS = 2 * MINUTE;

/** How far back the status bar looks for trouble that is still going on. */
const FAILING_WINDOW_MS = 10 * MINUTE;
/** Fewer failed tries than this in that time is noise. */
const FAILING_MIN = 3;

/** Kinds that say nothing about the hub or an account: the request's own fault, or a move. */
const QUIET_KINDS = new Set(["request", "moved"]);

/** Tries of a problem that were not seen to go through afterwards. */
export function unrecovered(problem: Problem): number {
  return Math.max(0, problem.count - problem.recovered);
}

/**
 * Failed tries by kind over the last few minutes that did not recover, when
 * there are enough of them to mean something is failing now. Empty otherwise.
 */
export function failingNow(problems: Problem[], now: number): Map<string, number> {
  const kinds = new Map<string, number>();
  let total = 0;
  for (const problem of problems) {
    if (QUIET_KINDS.has(problem.kind)) continue;
    if (now - Date.parse(problem.last_at) > FAILING_WINDOW_MS) continue;
    const open = unrecovered(problem);
    if (open === 0) continue;
    kinds.set(problem.kind, (kinds.get(problem.kind) ?? 0) + open);
    total += open;
  }
  return total >= FAILING_MIN ? kinds : new Map();
}

/**
 * The account a conversation would go to if it were routed afresh: the first
 * in the hub's order for its model that can take work. Undefined when the hub
 * has no order for it or none has room.
 */
export function nextInLine(
  report: QuotaReport | undefined,
  provider: string,
  model: string,
): RankedAccount | undefined {
  const groups = (report?.routing ?? []).filter((routing) => routing.provider === provider);
  // A group named for some models wins over the provider's default group.
  const group =
    groups.find(
      (routing) =>
        (routing.models ?? []).length > 0 && appliesTo({ models: routing.models }, model),
    ) ?? groups.find((routing) => (routing.models ?? []).length === 0);
  return group?.order.find((entry) => !entry.blocked);
}
