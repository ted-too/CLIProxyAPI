import { describe, expect, it } from "vitest";

import { failingNow, groupConversations, nextInLine, splitShort, unrecovered } from "./activity";
import type { LiveConversation, Problem, QuotaReport } from "./types";

const now = Date.parse("2026-12-11T04:00:00Z");
const at = (minutesAgo: number) => new Date(now - minutesAgo * 60_000).toISOString();

function problem(kind: string, minutesAgo: number, count: number, recovered = 0): Problem {
  return {
    at: at(minutesAgo),
    last_at: at(minutesAgo),
    kind,
    count,
    recovered,
    provider: "claude",
    auth_index: "a",
  };
}

describe("failingNow", () => {
  it("is empty for a stray failure or nothing at all", () => {
    expect(failingNow({ upstream: 2 })).toEqual([]);
    expect(failingNow({})).toEqual([]);
    expect(failingNow(undefined)).toEqual([]);
    expect(failingNow(null)).toEqual([]);
  });

  it("lists the kinds, largest first, once there are enough", () => {
    expect(failingNow({ network: 2, overloaded: 4, auth: 0 })).toEqual([
      ["overloaded", 4],
      ["network", 2],
    ]);
  });
});

describe("unrecovered", () => {
  it("never goes below nothing", () => {
    expect(unrecovered(problem("upstream", 1, 2, 5))).toBe(0);
  });
});

describe("nextInLine", () => {
  const entry = (auth_index: string, blocked: boolean, rank: number) => ({
    rank,
    auth_index,
    label: auth_index,
    basis: blocked ? ("exhausted" as const) : ("window_reset" as const),
    blocked,
  });
  const report = {
    routing: [
      { provider: "claude", order: [entry("a", true, 1), entry("b", false, 2)] },
      { provider: "claude", models: ["fable"], order: [entry("c", false, 1)] },
      { provider: "antigravity", order: [entry("g", true, 1)] },
    ],
  } as unknown as QuotaReport;

  it("takes the first account with room in the group for the model", () => {
    expect(nextInLine(report, "claude", "claude-opus-5-5")?.auth_index).toBe("b");
    expect(nextInLine(report, "claude", "claude-fable-5-2")?.auth_index).toBe("c");
  });

  it("is undefined when nothing has room or nothing is known", () => {
    expect(nextInLine(report, "antigravity", "gemini-4")).toBeUndefined();
    expect(nextInLine(undefined, "claude", "x")).toBeUndefined();
    expect(nextInLine(report, "codex", "gpt")).toBeUndefined();
  });
});

describe("groupConversations", () => {
  const live = (
    session_id: string,
    minutesAgo: number,
    requests: number,
    parent?: string,
  ): LiveConversation => ({
    session_id,
    provider: "claude",
    model: "m",
    auth_index: "a",
    bound: false,
    started_at: at(90),
    last_at: at(minutesAgo),
    moves: 0,
    total: {
      requests,
      input_tokens: requests * 100,
      uncached_tokens: 0,
      cache_read_tokens: requests * 50,
      cache_write_tokens: 0,
      output_tokens: 0,
      hit_rate: 0.5,
    },
    ...(parent ? { parent_session_id: parent } : {}),
  });

  it("folds side conversations under their parent and adds them up", () => {
    const groups = groupConversations([
      live("claude:s1", 20, 10),
      live("claude:s1:agent:a", 5, 2, "claude:s1"),
      // Nested, and named only by its id.
      live("claude:s1:agent:a:agent:b", 1, 1),
      live("claude:s2", 3, 7),
    ]);
    expect(groups.map((group) => group.main.session_id)).toEqual(["claude:s1", "claude:s2"]);
    const first = groups[0];
    expect(first?.side.map((side) => side.session_id)).toEqual([
      "claude:s1:agent:a:agent:b",
      "claude:s1:agent:a",
    ]);
    expect(first?.total.requests).toBe(13);
    expect(first?.total.hit_rate).toBe(0.5);
    expect(first?.lastAt).toBe(now - 60_000);
  });

  it("sets short calls apart, but not a conversation with side conversations", () => {
    const { groups, short } = splitShort(
      groupConversations([
        live("claude:s1", 20, 10),
        live("claude:title", 4, 1),
        live("claude:s3", 9, 2),
        // Two requests of its own, but it started a subagent.
        live("claude:s4", 8, 2),
        live("claude:s4:agent:a", 7, 1, "claude:s4"),
        live("claude:s5", 2, 3),
      ]),
    );
    expect(groups.map((group) => group.main.session_id)).toEqual([
      "claude:s5",
      "claude:s4",
      "claude:s1",
    ]);
    expect(short.map((conversation) => conversation.session_id)).toEqual([
      "claude:title",
      "claude:s3",
    ]);
  });

  it("leaves a side conversation on its own when its parent is not listed", () => {
    const groups = groupConversations([live("claude:gone:agent:a", 2, 3, "claude:gone")]);
    expect(groups).toHaveLength(1);
    expect(groups[0]?.side).toEqual([]);
  });
});
