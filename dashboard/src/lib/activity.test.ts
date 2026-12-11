import { describe, expect, it } from "vitest";

import { failingNow, nextInLine, unrecovered } from "./activity";
import type { Problem, QuotaReport } from "./types";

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
