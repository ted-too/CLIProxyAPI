import { describe, expect, it } from "vitest";

import {
  contextSize,
  modelMark,
  newModels,
  providerIssues,
  sortedModels,
  unknownModels,
} from "./providers";
import type { Problem, ProviderModel, ProviderReport } from "./types";

const NOW = Date.parse("2026-12-12T12:00:00Z");
const ago = (minutes: number) => new Date(NOW - minutes * 60_000).toISOString();

const model = (id: string, over: Partial<ProviderModel> = {}): ProviderModel => ({
  id,
  accounts: ["a", "b"],
  reported: true,
  in_catalogue: true,
  ...over,
});

const provider = (over: Partial<ProviderReport> = {}): ProviderReport => ({
  provider: "codex",
  accounts: 2,
  reads_limits: true,
  lists_models: true,
  models: [],
  ...over,
});

const problem = (over: Partial<Problem>): Problem => ({
  at: ago(5),
  last_at: ago(5),
  kind: "auth",
  count: 3,
  recovered: 0,
  provider: "codex",
  auth_index: "a",
  ...over,
});

describe("modelMark", () => {
  it("marks a model its accounts began listing lately as new", () => {
    const days = (n: number) => Math.floor((NOW - n * 86_400_000) / 1000);
    expect(modelMark(model("gpt-6.3-astra", { first_seen: days(3) }), provider(), NOW)).toBe("new");
    expect(modelMark(model("gpt-6.3-astra", { first_seen: days(30) }), provider(), NOW)).toBeNull();
    // One that was there from the first read has no date, and is not new.
    expect(modelMark(model("gated", { in_catalogue: false }), provider(), NOW)).toBeNull();
  });

  it("marks a model one account of several serves", () => {
    expect(modelMark(model("mythos", { accounts: ["a"] }), provider(), NOW)).toBe("only");
    expect(
      modelMark(model("mythos", { accounts: ["a"] }), provider({ accounts: 1 }), NOW),
    ).toBeNull();
  });

  it("marks a catalogue model no account lists, once every account has answered", () => {
    const old = model("old", { reported: false });
    expect(modelMark(old, provider(), NOW)).toBe("unlisted");
    expect(modelMark(old, provider({ models_unread: ["b"] }), NOW)).toBeNull();
    expect(modelMark(old, provider({ lists_models: false }), NOW)).toBeNull();
  });
});

describe("sortedModels", () => {
  it("puts what is worth noticing first and what nobody lists last", () => {
    const report = provider({
      models: [
        model("plain"),
        model("old", { reported: false }),
        model("only", { accounts: ["a"] }),
        model("new", { first_seen: Math.floor(NOW / 1000) - 3600 }),
        model("plain-2"),
      ],
    });
    expect(sortedModels(report, NOW).map((m) => m.id)).toEqual([
      "new",
      "only",
      "plain",
      "plain-2",
      "old",
    ]);
    expect(newModels(report, NOW).map((m) => m.id)).toEqual(["new"]);
  });
});

describe("providerIssues", () => {
  it("is empty when nothing is wrong", () => {
    expect(providerIssues(provider(), [], new Set(["a", "b"]), NOW)).toEqual([]);
  });

  it("names a provider the hub cannot read", () => {
    const issues = providerIssues(
      provider({ reads_limits: false, lists_models: false }),
      [],
      new Set(),
      NOW,
    );
    expect(issues).toEqual([{ kind: "limits" }]);
  });

  it("names a model list that stays unread after the account's limits were read", () => {
    const report = provider({ models_unread: ["a", "b"] });
    expect(providerIssues(report, [], new Set(["a"]), NOW)).toEqual([
      { kind: "models", accounts: ["a"] },
    ]);
    // An account nothing has been read from yet is still to come.
    expect(providerIssues(report, [], new Set(), NOW)).toEqual([]);
  });

  it("counts this provider's tries of the last hour that did not go through", () => {
    const problems = [
      problem({ kind: "auth", count: 3, recovered: 1 }),
      problem({ kind: "overloaded", count: 5 }),
      problem({ kind: "overloaded", count: 2, recovered: 2 }),
      problem({ kind: "auth", count: 9, last_at: ago(90) }),
      problem({ kind: "request", count: 4 }),
      problem({ kind: "moved", count: 1 }),
      problem({ kind: "network", count: 7, provider: "claude" }),
    ];
    expect(providerIssues(provider(), problems, new Set(["a", "b"]), NOW)).toEqual([
      { kind: "failing", problem: "overloaded", count: 5 },
      { kind: "failing", problem: "auth", count: 2 },
    ]);
  });
});

describe("unknownModels", () => {
  it("lists models asked for in the last hour that are still not offered", () => {
    const problems = [
      problem({ kind: "unknown_model", provider: "", model: "gpt-6.3-astra", last_at: ago(20) }),
      problem({ kind: "unknown_model", provider: "", model: "gpt-7", last_at: ago(2) }),
      problem({ kind: "unknown_model", provider: "", model: "served-now", recovered: 3 }),
      problem({ kind: "unknown_model", provider: "", model: "yesterday", last_at: ago(600) }),
      problem({ kind: "auth", model: "gpt-6-astra" }),
    ];
    expect(unknownModels(problems, NOW)).toEqual(["gpt-7", "gpt-6.3-astra"]);
  });
});

describe("contextSize", () => {
  it("is short", () => {
    expect(contextSize(272000)).toBe("272K");
    expect(contextSize(1_000_000)).toBe("1M");
    expect(contextSize(undefined)).toBe("");
  });
});
