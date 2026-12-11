import { appliesTo } from "./pool";
import type { CacheTally, LiveConversation, Problem, QuotaReport, RankedAccount } from "./types";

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

/** A conversation with the side conversations started from it, such as its subagents. */
export type ConversationGroup = {
  main: LiveConversation;
  /** Its side conversations, most recent first. */
  side: LiveConversation[];
  /** When any of them last finished a request. */
  lastAt: number;
  /** All of them added up. */
  total: CacheTally;
};

/** The conversation a side conversation was started from: what the hub says, or what its id shows. */
function parentOf(conversation: LiveConversation): string {
  if (conversation.parent_session_id) return conversation.parent_session_id;
  const cut = conversation.session_id.lastIndexOf(":agent:");
  return cut > 0 ? conversation.session_id.slice(0, cut) : "";
}

/**
 * Folds side conversations under the conversation they belong to, however
 * deep, most recently active group first. A side conversation whose parent is
 * not in the list stands on its own.
 */
export function groupConversations(conversations: LiveConversation[]): ConversationGroup[] {
  const byId = new Map(
    conversations.map((conversation) => [conversation.session_id, conversation]),
  );
  const rootOf = (conversation: LiveConversation): LiveConversation => {
    let top = conversation;
    // The bound keeps a loop in bad data from running forever.
    for (let depth = 0; depth < 8; depth++) {
      const parent = byId.get(parentOf(top));
      if (!parent || parent === top) break;
      top = parent;
    }
    return top;
  };
  const members = new Map<string, LiveConversation[]>();
  for (const conversation of conversations) {
    const main = rootOf(conversation);
    const list = members.get(main.session_id) ?? [];
    if (conversation !== main) list.push(conversation);
    members.set(main.session_id, list);
  }
  const groups: ConversationGroup[] = [];
  for (const [id, side] of members) {
    const main = byId.get(id);
    if (!main) continue;
    side.sort((a, b) => Date.parse(b.last_at) - Date.parse(a.last_at));
    groups.push({ main, side, ...addUp([main, ...side]) });
  }
  return groups.toSorted((a, b) => b.lastAt - a.lastAt);
}

/** Several conversations as one figure: their tallies added and the latest of their last requests. */
export function addUp(conversations: LiveConversation[]): { total: CacheTally; lastAt: number } {
  const total: CacheTally = {
    requests: 0,
    input_tokens: 0,
    uncached_tokens: 0,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
    output_tokens: 0,
    hit_rate: 0,
  };
  let lastAt = 0;
  for (const conversation of conversations) {
    lastAt = Math.max(lastAt, Date.parse(conversation.last_at) || 0);
    total.requests += conversation.total.requests;
    total.input_tokens += conversation.total.input_tokens;
    total.uncached_tokens += conversation.total.uncached_tokens;
    total.cache_read_tokens += conversation.total.cache_read_tokens;
    total.cache_write_tokens += conversation.total.cache_write_tokens;
    total.output_tokens += conversation.total.output_tokens;
  }
  total.hit_rate = total.input_tokens > 0 ? total.cache_read_tokens / total.input_tokens : 0;
  return { total, lastAt };
}

/** A conversation of at most this many requests, with nothing started from it, is a short call. */
const SHORT_REQUESTS = 2;

/**
 * Sets apart the short calls: one-off requests such as a client naming a
 * chat, which arrive as conversations of their own with no parent to fold
 * under. A conversation that has only just begun is among them until its
 * third request.
 */
export function splitShort(groups: ConversationGroup[]): {
  groups: ConversationGroup[];
  short: LiveConversation[];
} {
  const isShort = (group: ConversationGroup) =>
    group.side.length === 0 && group.total.requests <= SHORT_REQUESTS;
  return {
    groups: groups.filter((group) => !isShort(group)),
    short: groups.filter(isShort).map((group) => group.main),
  };
}
