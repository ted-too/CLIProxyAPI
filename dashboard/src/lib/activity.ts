import { appliesTo } from "./pool";
import type { Problem, QuotaReport, RankedAccount } from "./types";

const MINUTE = 60_000;

/** A conversation counts as active while its latest request ended this recently. */
export const ACTIVE_MS = 2 * MINUTE;

/** Fewer failed tries than this in the hub's ten-minute window is noise. */
const FAILING_MIN = 3;

/** Tries of a problem that were not seen to go through afterwards. */
export function unrecovered(problem: Problem): number {
  return Math.max(0, problem.count - problem.recovered);
}

/**
 * What is failing now, by kind, largest first: the hub's count of recent
 * tries that did not recover, when there are enough of them to mean
 * something. Empty otherwise.
 */
export function failingNow(failing: Record<string, number> | null | undefined): [string, number][] {
  const kinds = Object.entries(failing ?? {}).filter(([, count]) => count > 0);
  const total = kinds.reduce((sum, [, count]) => sum + count, 0);
  return total >= FAILING_MIN ? kinds.toSorted((a, b) => b[1] - a[1]) : [];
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
