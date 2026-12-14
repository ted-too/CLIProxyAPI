import { describe, expect, it } from "vitest";

import {
  accountSeries,
  appliesTo,
  burnRate,
  drainSeries,
  familiesOf,
  poolAccounts,
  poolSeries,
  project,
  shortLimits,
  tightestWindow,
  valueAt,
  type Family,
  type PoolAccount,
  type Projection,
  type ShortLimit,
} from "./pool";
import type { AccountHistory, QuotaReport, QuotaWindow } from "./types";

const HOUR = 3_600_000;
const DAY = 24 * HOUR;
const NOW = Date.parse("2026-12-10T12:00:00Z");
const iso = (ms: number) => new Date(ms).toISOString();
const seconds = (ms: number) => Math.floor(ms / 1000);

const GENERAL: Family = { key: "", models: [] };
const THIRD_PARTY: Family = { key: "claude,gpt", models: ["claude", "gpt"] };

function weekly(
  id: string,
  used: number,
  resetsInMs: number | null,
  scope: Partial<QuotaWindow> = {},
): QuotaWindow {
  return {
    id,
    kind: "weekly",
    label: id,
    used_percent: used,
    ...(resetsInMs === null ? {} : { resets_at: iso(NOW + resetsInMs) }),
    ...scope,
  };
}

function report(): QuotaReport {
  return {
    generated_at: iso(NOW),
    strategy: "soonest-reset",
    min_refresh_interval_seconds: 300,
    accounts: [
      {
        auth_index: "one",
        provider: "antigravity",
        label: "one@example.com",
        checked_at: iso(NOW),
        usage_at: iso(NOW),
        windows: [
          weekly("gemini-weekly", 100, 3 * DAY, { except_models: ["claude", "gpt"] }),
          weekly("3p-weekly", 0, null, { models: ["claude", "gpt"] }),
          {
            id: "gemini-5h",
            kind: "session",
            label: "5h",
            used_percent: 12,
            except_models: ["claude", "gpt"],
          },
        ],
        banked_resets: [
          {
            id: "b1",
            label: "Reset",
            clears: ["gemini-weekly"],
            count: 1,
            usable: true,
            requires_limit: false,
            expires_at: iso(NOW + DAY),
          },
        ],
      },
      {
        auth_index: "two",
        provider: "antigravity",
        label: "two@example.com",
        checked_at: iso(NOW),
        usage_at: iso(NOW),
        windows: [
          weekly("gemini-weekly", 40, 5 * DAY, { except_models: ["claude", "gpt"] }),
          weekly("3p-weekly", 50, 6 * DAY, { models: ["claude", "gpt"] }),
        ],
        banked_resets: [],
      },
    ],
    routing: [
      {
        provider: "antigravity",
        order: [
          {
            rank: 1,
            auth_index: "two",
            label: "two@example.com",
            basis: "window_reset",
            blocked: false,
          },
          {
            rank: 2,
            auth_index: "one",
            label: "one@example.com",
            basis: "exhausted",
            blocked: true,
          },
        ],
      },
      {
        provider: "antigravity",
        models: ["claude", "gpt"],
        order: [
          {
            rank: 1,
            auth_index: "two",
            label: "two@example.com",
            basis: "window_reset",
            blocked: false,
          },
          {
            rank: 2,
            auth_index: "one",
            label: "one@example.com",
            basis: "no_deadline",
            blocked: false,
          },
        ],
      },
    ],
    recommendations: [],
  };
}

describe("model families", () => {
  it("matches windows the way the hub does", () => {
    expect(appliesTo({ except_models: ["claude", "gpt"] }, "")).toBe(true);
    expect(appliesTo({ except_models: ["claude", "gpt"] }, "claude-sonnet-5-5")).toBe(false);
    expect(appliesTo({ models: ["claude", "gpt"] }, "")).toBe(false);
    expect(appliesTo({ models: ["claude", "gpt"] }, "GPT-oss")).toBe(true);
    expect(appliesTo({}, "anything")).toBe(true);
    const fable = { models: ["fable"], also_models: ["claude-mythos-5-2"] };
    expect(appliesTo(fable, "claude-mythos-5-2")).toBe(true);
    expect(appliesTo(fable, "claude-opus-5-5")).toBe(false);
  });

  it("lists one family per routing order", () => {
    expect(familiesOf(report(), "antigravity")).toEqual([GENERAL, THIRD_PARTY]);
    expect(familiesOf(report(), "claude")).toEqual([GENERAL]);
  });

  it("reads each account against the family's own limits", () => {
    const general = poolAccounts(report(), "antigravity", GENERAL, NOW);
    expect(general.map((account) => [account.authIndex, account.used])).toEqual([
      ["two", 40],
      ["one", 100],
    ]);
    expect(general[1]?.banked).toHaveLength(1);
    expect(general[1]?.session).toHaveLength(1);

    const thirdParty = poolAccounts(report(), "antigravity", THIRD_PARTY, NOW);
    expect(
      thirdParty.map((account) => [account.authIndex, account.used, account.resetsAt]),
    ).toEqual([
      ["two", 50, NOW + 6 * DAY],
      ["one", 0, null],
    ]);
    // A banked reset for the Gemini limit does not count towards Claude and GPT.
    expect(thirdParty[1]?.banked).toHaveLength(0);
  });
});

function account(
  authIndex: string,
  used: number,
  resetsInMs: number | null,
  extra: Partial<PoolAccount> = {},
): PoolAccount {
  return {
    authIndex,
    label: authIndex,
    used,
    resetsAt: resetsInMs === null ? null : NOW + resetsInMs,
    reserve: 2,
    weekly: [],
    session: [],
    size: 1,
    windows: [],
    provider: "claude",
    banked: [],
    allBanked: [],
    action: undefined,
    rank: undefined,
    error: undefined,
    usageAt: NOW,
    ...extra,
  };
}

function history(points: [number, number, number?][]): AccountHistory {
  return {
    auth_index: "a",
    provider: "claude",
    label: "a",
    windows: [
      {
        id: "seven_day",
        kind: "weekly",
        points: points.map(([offset, used, reset]) => ({
          t: seconds(NOW + offset),
          u: used,
          ...(reset === undefined ? {} : { r: seconds(NOW + reset) }),
        })),
      },
    ],
  };
}

describe("recorded series", () => {
  it("drops to zero when a reset time passes between readings", () => {
    const steps = accountSeries(
      history([
        [-30 * HOUR, 60, -20 * HOUR],
        [-10 * HOUR, 5, 6 * DAY],
      ]),
      account("a", 8, 6 * DAY),
      GENERAL,
      NOW,
    );
    expect(steps.map((step) => [step.t - NOW, step.v])).toEqual([
      [-30 * HOUR, 60],
      [-20 * HOUR, 0],
      [-10 * HOUR, 5],
      [0, 8],
    ]);
    expect(valueAt(steps, NOW - 25 * HOUR)).toBe(60);
    expect(valueAt(steps, NOW - 31 * HOUR)).toBeNull();
  });

  it("takes the fullest of the limits that apply", () => {
    const both: AccountHistory = {
      auth_index: "a",
      provider: "claude",
      label: "a",
      windows: [
        { id: "seven_day", kind: "weekly", points: [{ t: seconds(NOW - 2 * HOUR), u: 10 }] },
        {
          id: "fable",
          kind: "weekly",
          models: ["fable"],
          points: [{ t: seconds(NOW - HOUR), u: 70 }],
        },
        { id: "five_hour", kind: "session", points: [{ t: seconds(NOW - HOUR), u: 99 }] },
      ],
    };
    const fable = accountSeries(
      both,
      account("a", 70, DAY),
      { key: "fable", models: ["fable"] },
      NOW,
    );
    expect(fable.map((step) => step.v)).toEqual([10, 70]);
    expect(accountSeries(both, account("a", 10, DAY), GENERAL, NOW).map((step) => step.v)).toEqual([
      10,
    ]);
  });

  it("sums what is left and reports resets as gains", () => {
    const a = [
      { t: NOW - 4 * HOUR, v: 50 },
      { t: NOW - 2 * HOUR, v: 0 },
    ];
    // First read within the hour: taken to have held its value from the start.
    const b = [{ t: NOW - 3.5 * HOUR, v: 20 }];
    // Added to the hub later: it joins when it was first read.
    const c = [{ t: NOW - HOUR, v: 10 }];
    const { points, events } = poolSeries([a, b, c], NOW - 10 * HOUR, NOW);
    expect(points).toEqual([
      { t: NOW - 4 * HOUR, remaining: 130, capacity: 200 },
      { t: NOW - 3.5 * HOUR, remaining: 130, capacity: 200 },
      { t: NOW - 2 * HOUR, remaining: 180, capacity: 200 },
      { t: NOW - HOUR, remaining: 270, capacity: 300 },
    ]);
    expect(events).toEqual([{ t: NOW - 2 * HOUR, gain: 50 }]);
    // A range that opens mid-history starts from what was known then.
    expect(poolSeries([a, b], NOW - 2.5 * HOUR, NOW).points[0]).toEqual({
      t: NOW - 2.5 * HOUR,
      remaining: 130,
      capacity: 200,
    });
  });
});

describe("burn rate", () => {
  const steps = [
    { t: NOW - 5 * HOUR, v: 10 },
    { t: NOW - 2 * HOUR, v: 16 },
    { t: NOW - 1 * HOUR, v: 0 },
    { t: NOW - 0.5 * HOUR, v: 3 },
  ];

  it("counts use and ignores resets", () => {
    expect(burnRate([steps], NOW, 3 * HOUR).perHour).toBeCloseTo(3);
    expect(burnRate([steps], NOW, HOUR).perHour).toBeCloseTo(3);
  });

  it("uses the history there is when it is shorter than asked", () => {
    const young = [
      { t: NOW - 2 * HOUR, v: 0 },
      { t: NOW - HOUR, v: 4 },
    ];
    const burn = burnRate([young], NOW, 6 * HOUR);
    expect(burn.spanMs).toBe(2 * HOUR);
    expect(burn.perHour).toBeCloseTo(2);
    expect(burn.known).toBe(true);
  });

  it("does not guess a rate from under an hour of history", () => {
    const burn = burnRate(
      [
        [
          { t: NOW - 20 * 60_000, v: 1 },
          { t: NOW - 60_000, v: 3 },
        ],
      ],
      NOW,
      3 * HOUR,
    );
    expect(burn).toEqual({ perHour: 0, spanMs: 20 * 60_000, known: false });
  });

  it("bins use per hour", () => {
    const bins = drainSeries([steps], NOW - 3 * HOUR, NOW);
    // Use lands in the hour whose reading showed it; the reset in the middle hour is not use.
    expect(bins.map((bin) => bin.v)).toEqual([6, 0, 3]);
  });
});

describe("projection", () => {
  it("drains the account that resets soonest, then the next", () => {
    const projection = project(
      [account("late", 0, 5 * DAY), account("soon", 50, DAY)],
      4,
      NOW,
      NOW + 2 * DAY,
    );
    // 48% of room on "soon" above its 2% reserve lasts 12 hours at 4% an hour.
    const half = projection.accounts["soon"]?.find((vertex) => vertex.t === NOW + 12 * HOUR);
    expect(half?.v).toBeCloseTo(2);
    expect(
      projection.accounts["late"]?.find((vertex) => vertex.t === NOW + 12 * HOUR)?.v,
    ).toBeCloseTo(100);
    // Its reset gives back what it had used.
    expect(projection.events[0]).toEqual({ t: NOW + DAY, gain: expect.closeTo(98, 5) });
    expect(projection.nextReset).toEqual({
      t: NOW + DAY,
      gain: expect.closeTo(98, 5),
      authIndex: "soon",
    });
    expect(projection.poolEmpty).toBeNull();
    expect(projection.line[0]).toEqual({ t: NOW, v: 150 });
  });

  it("uses the last of a nearly full account only when nothing else has room", () => {
    const projection = project(
      [account("a", 90, 3 * DAY), account("b", 95, 4 * DAY)],
      10,
      NOW,
      NOW + DAY,
    );
    // Both keep their reserve until neither has room above it.
    expect(projection.accounts["a"]?.find((vertex) => vertex.t === NOW + HOUR)?.v).toBeCloseTo(2);
    expect(projection.accounts["b"]?.find((vertex) => vertex.t === NOW + HOUR)?.v).toBeCloseTo(3);
    expect(projection.firstEmpty).not.toBeNull();
    // Room above the reserves (8% and 3%) lasts just over an hour at 10% an hour.
    expect((projection.reserveReached ?? 0) - NOW).toBe(HOUR);
    expect(projection.poolEmpty).not.toBeNull();
    expect((projection.poolEmpty ?? 0) - NOW).toBeLessThanOrEqual(2 * HOUR);
    expect(projection.line.at(-1)?.v).toBeCloseTo(0);
  });

  it("puts an account with an expiring banked reset first", () => {
    const banked = account("banked", 10, 6 * DAY, {
      banked: [
        {
          id: "r",
          label: "Reset",
          clears: ["w"],
          count: 1,
          usable: true,
          requires_limit: false,
          expires_at: iso(NOW + 12 * HOUR),
        },
      ],
    });
    const projection = project([account("plain", 10, 2 * DAY), banked], 5, NOW, NOW + 2 * HOUR);
    expect(projection.accounts["banked"]?.at(-1)?.v).toBeCloseTo(80);
    expect(projection.accounts["plain"]?.at(-1)?.v).toBeCloseTo(90);
  });

  it("starts an unused limit's week when it is first used", () => {
    const projection = project([account("fresh", 0, null)], 1, NOW, NOW + 8 * DAY);
    expect(projection.events[0]?.t).toBe(NOW + 7 * DAY);
    expect(projection.line.at(-1)?.v).toBeGreaterThan(70);
  });

  it("stays flat with no use", () => {
    const projection = project([account("a", 30, DAY)], 0, NOW, NOW + 2 * DAY);
    expect(projection.firstEmpty).toBeNull();
    expect(projection.events).toEqual([{ t: NOW + DAY, gain: 30 }]);
    expect(projection.line.at(-1)?.v).toBe(100);
  });
});

describe("short limits", () => {
  const short = (extra: Partial<ShortLimit> = {}): ShortLimit => ({
    used: 0,
    resetsAt: null,
    reserve: 0,
    perWeekly: 0,
    length: 5 * HOUR,
    ...extra,
  });
  const leftAt = (projection: Projection, authIndex: string, t: number) =>
    projection.accounts[authIndex]?.find((vertex) => vertex.t === t)?.v;

  it("leaves an account alone while its short limit is full", () => {
    const projection = project([account("a", 50, 3 * DAY)], 4, NOW, NOW + 4 * HOUR, [
      [short({ used: 100, resetsAt: NOW + 2 * HOUR })],
    ]);
    expect(projection.stalls).toEqual([{ t: NOW, until: NOW + 2 * HOUR }]);
    expect(leftAt(projection, "a", NOW + 2 * HOUR)).toBe(50);
    // Two hours of work at 4% an hour once it is back.
    expect(projection.line.at(-1)?.v).toBeCloseTo(42);
    expect(projection.poolEmpty).toBeNull();
  });

  it("fills a short limit as work lands and rests the account until it refills", () => {
    // One full short limit is a tenth of the week, and its clock starts with the first work.
    const projection = project([account("a", 0, 3 * DAY)], 5, NOW, NOW + 6 * HOUR, [
      [short({ perWeekly: 10 })],
    ]);
    expect(projection.stalls).toEqual([{ t: NOW + 2 * HOUR, until: NOW + 5 * HOUR }]);
    expect(leftAt(projection, "a", NOW + 5 * HOUR)).toBeCloseTo(90);
    expect(leftAt(projection, "a", NOW + 6 * HOUR)).toBeCloseTo(85);
  });

  it("sends work elsewhere while an account waits, and back to it after", () => {
    const projection = project(
      [account("soon", 0, DAY), account("late", 0, 5 * DAY)],
      4,
      NOW,
      NOW + 5 * HOUR,
      [[short({ used: 100, resetsAt: NOW + 3 * HOUR })], []],
    );
    expect(projection.stalls).toEqual([]);
    expect(leftAt(projection, "late", NOW + 5 * HOUR)).toBeCloseTo(88);
    expect(leftAt(projection, "soon", NOW + 5 * HOUR)).toBeCloseTo(92);
  });

  // Two 3-hour windows: 100 points in the first, 60 so far in the second, while the week rose 20.
  const first = NOW - 4 * HOUR;
  const second = NOW + HOUR;
  const busyHistory: AccountHistory = {
    auth_index: "busy",
    provider: "claude",
    label: "busy",
    windows: [
      {
        id: "five_hour",
        kind: "session",
        points: [
          { t: seconds(NOW - 7 * HOUR + 5 * 60_000), u: 0, r: seconds(first) },
          { t: seconds(NOW - 6 * HOUR), u: 50, r: seconds(first) },
          { t: seconds(NOW - 5 * HOUR), u: 100, r: seconds(first) },
          { t: seconds(NOW - 4 * HOUR), u: 0 },
          { t: seconds(NOW - 2 * HOUR + 5 * 60_000), u: 20, r: seconds(second) },
          { t: seconds(NOW - HOUR), u: 60, r: seconds(second) },
        ],
      },
    ],
  };
  const busyWeek = [
    { t: NOW - 7 * HOUR + 5 * 60_000, v: 10 },
    { t: NOW - 6 * HOUR, v: 16 },
    { t: NOW - 5 * HOUR, v: 22 },
    { t: NOW - 2 * HOUR + 5 * 60_000, v: 25 },
    { t: NOW - HOUR, v: 30 },
  ];
  const window = (used: number, resetsInMs: number | null): QuotaWindow => ({
    id: "five_hour",
    kind: "session",
    label: "5-hour limit",
    used_percent: used,
    reserve_percent: 20,
    ...(resetsInMs === null ? {} : { resets_at: iso(NOW + resetsInMs) }),
  });

  it("measures what a short limit costs the week, and how long it runs, from history", () => {
    const busy = account("busy", 30, 3 * DAY, { size: 5, session: [window(60, HOUR)] });
    expect(shortLimits([busy], [busyWeek], new Map([["busy", busyHistory]]), NOW)).toEqual([
      [{ used: 60, resetsAt: second, reserve: 20, perWeekly: 8, length: 3 * HOUR }],
    ]);
  });

  it("gives an account with no use of its own the figure of others its size", () => {
    const busy = account("busy", 30, 3 * DAY, { size: 5, session: [window(60, HOUR)] });
    // Its last reading is of a window that has since refilled.
    const quiet = account("quiet", 0, null, { size: 5, session: [window(100, -HOUR)] });
    const larger = account("larger", 0, null, { size: 10, session: [window(0, null)] });
    const limits = shortLimits(
      [busy, quiet, larger],
      [busyWeek, [], []],
      new Map([["busy", busyHistory]]),
      NOW,
    );
    expect(limits[1]).toEqual([
      { used: 0, resetsAt: null, reserve: 20, perWeekly: 8, length: 3 * HOUR },
    ]);
    expect(limits[2]).toEqual([
      { used: 0, resetsAt: null, reserve: 20, perWeekly: 0, length: 5 * HOUR },
    ]);
  });
});

describe("plan sizes", () => {
  it("counts a larger plan for more of the pool", () => {
    const big = [
      { t: NOW - 4 * HOUR, v: 50 },
      { t: NOW - 2 * HOUR, v: 60 },
    ];
    const small = [{ t: NOW - 4 * HOUR, v: 50 }];
    const { points } = poolSeries([big, small], NOW - 10 * HOUR, NOW, [10, 5]);
    // Half of a 10x and half of a 5x: 750 of 1500.
    expect(points[0]).toEqual({ t: NOW - 4 * HOUR, remaining: 750, capacity: 1500 });
    expect(points.at(-1)?.remaining).toBe(650);
    // Ten points of the 10x in four hours is 100 pool points: 25 an hour.
    expect(burnRate([big, small], NOW, 4 * HOUR, [10, 5]).perHour).toBeCloseTo(25);
  });

  it("drains a small plan faster for the same work", () => {
    const small = project([account("small", 0, DAY, { size: 5 })], 10, NOW, NOW + 2 * HOUR);
    const large = project([account("large", 0, DAY, { size: 10 })], 10, NOW, NOW + 2 * HOUR);
    // Twenty pool points of work: 4% of the 5x, 2% of the 10x.
    expect(small.accounts["small"]?.at(-1)?.v).toBeCloseTo(96);
    expect(large.accounts["large"]?.at(-1)?.v).toBeCloseTo(98);
    expect(small.line[0]?.v).toBe(500);
    expect(large.line.at(-1)?.v).toBeCloseTo(980);
  });
});

describe("tightestWindow", () => {
  const limit = (id: string, used: number, resetIn?: number): QuotaWindow =>
    ({
      id,
      kind: "weekly",
      label: id,
      used_percent: used,
      ...(resetIn === undefined ? {} : { resets_at: iso(NOW + resetIn) }),
    }) as QuotaWindow;

  it("is the limit with the least left", () => {
    const found = tightestWindow([limit("a", 20, DAY), limit("b", 91, HOUR), limit("c", 60)], NOW);
    expect(found?.window.id).toBe("b");
    expect(found?.left).toBe(9);
  });

  it("counts a limit whose reset has passed as full again", () => {
    const found = tightestWindow([limit("gone", 100, -HOUR), limit("b", 40, DAY)], NOW);
    expect(found?.window.id).toBe("b");
  });

  it("is null without limits", () => {
    expect(tightestWindow([], NOW)).toBeNull();
  });
});
