import { describe, expect, it } from "vitest";

import { money, roundMoney } from "./format";
import type { UsageAccount, UsageFigures } from "./types";
import { accountReturn, axisTicks, foldRows, multiple, pooledReturn, sumFigures } from "./usage";

const figures = (cost: number, tokens: number, over: Partial<UsageFigures> = {}): UsageFigures => ({
  requests: 1,
  tokens: { input: tokens, cache_read: 0, cache_write: 0, output: 0, total: tokens },
  cost: { input: cost, cache_read: 0, cache_write: 0, output: 0, total: cost },
  cache_savings: 0,
  ...over,
});

const account = (cost: number, over: Partial<UsageAccount> = {}): UsageAccount => ({
  ...figures(cost, 1000),
  auth_index: `a-${cost}`,
  provider: "claude",
  label: "someone@example.com",
  first_date: "2026-12-10",
  plan_days: 3,
  ...over,
});

describe("money", () => {
  it("writes dollars and cents, and does not call a little nothing", () => {
    expect(money(1416.194)).toBe("$1,416.19");
    expect(money(0.22)).toBe("$0.22");
    expect(money(0.004)).toBe("<$0.01");
    expect(money(0)).toBe("$0.00");
  });

  it("rounds a sum for an axis", () => {
    expect(roundMoney(0)).toBe("$0");
    expect(roundMoney(944.4)).toBe("$944");
    expect(roundMoney(1000)).toBe("$1K");
    expect(roundMoney(1250)).toBe("$1.3K");
    expect(roundMoney(12_400)).toBe("$12K");
    expect(roundMoney(2.5)).toBe("$2.50");
  });
});

describe("the return on a subscription", () => {
  it("is its use over its price for the days it was used", () => {
    expect(accountReturn(account(938.64, { monthly_cost: 200, plan_cost: 19.71 }))).toBeCloseTo(
      47.6,
      1,
    );
    expect(multiple(47.6)).toBe("48×");
    expect(multiple(2.44)).toBe("2.4×");
    expect(multiple(0.66)).toBe("0.7×");
  });

  it("has none without a price, or when the account is free", () => {
    expect(accountReturn(account(938.64))).toBeNull();
    expect(accountReturn(account(0.22, { monthly_cost: 0, plan_cost: 0 }))).toBeNull();
  });

  it("is pooled over the accounts that have a price, and no others", () => {
    const pooled = pooledReturn([
      account(900, { monthly_cost: 200, plan_cost: 20, estimated: true }),
      account(100, { monthly_cost: 100, plan_cost: 30 }),
      account(50),
      account(1, { monthly_cost: 0, plan_cost: 0 }),
    ]);
    expect(pooled).toEqual({ value: 1000, plans: 50, ratio: 20, estimated: true, counted: 2 });
    expect(pooledReturn([account(50)])).toBeNull();
  });
});

describe("folding small rows", () => {
  const rows = [
    { name: "big", ...figures(750, 2_500) },
    { name: "mid", ...figures(240, 300) },
    { name: "tiny", ...figures(1, 2) },
    { name: "tinier", ...figures(0.5, 1) },
    { name: "unknown", ...figures(0, 205, { unpriced_tokens: 205 }) },
  ];
  const names = (list: { name: string }[]) => list.map((row) => row.name);

  it("ranks by cost, folds what is under 1%, and sets unpriced rows aside", () => {
    const { shown, folded, unranked } = foldRows(rows, 991.5, "cost");
    expect(names(shown)).toEqual(["big", "mid"]);
    expect(names(folded)).toEqual(["tiny", "tinier"]);
    expect(names(unranked)).toEqual(["unknown"]);
  });

  it("ranks an unpriced row with the rest by tokens", () => {
    const { shown, folded, unranked } = foldRows(rows, 3008, "tokens");
    expect(names(shown)).toEqual(["big", "mid", "unknown"]);
    expect(names(folded)).toEqual(["tiny", "tinier"]);
    expect(unranked).toEqual([]);
  });

  it("leaves a lone small row where it is", () => {
    const { shown, folded } = foldRows(rows.slice(0, 3), 991, "cost");
    expect(names(shown)).toEqual(["big", "mid", "tiny"]);
    expect(folded).toEqual([]);
  });

  it("adds the folded rows up", () => {
    const sum = sumFigures([
      figures(1, 2),
      figures(0.5, 1, { unpriced_tokens: 1 }),
      figures(2, 4, { estimated_cost: 2 }),
    ]);
    expect(sum.cost.total).toBe(3.5);
    expect(sum.tokens.total).toBe(7);
    expect(sum.requests).toBe(3);
    expect(sum.unpriced_tokens).toBe(1);
    // How much of the sum is an estimate is carried too.
    expect(sum.estimated_cost).toBe(2);
    expect(sumFigures([figures(1, 2)])).not.toHaveProperty("estimated_cost");
  });
});

describe("axis steps", () => {
  it("are round and reach past the peak", () => {
    expect(axisTicks(944)).toEqual([0, 500, 1000]);
    expect(axisTicks(2.7e9)).toEqual([0, 1e9, 2e9, 3e9]);
    expect(axisTicks(0)).toEqual([0]);
  });
});
