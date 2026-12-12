import { describe, expect, it } from "vitest";

import { dayOf, endOfDay, lifetime, listOf, maskLabel, modelName } from "./format";

describe("maskLabel", () => {
  it("hides the domain as well as the name", () => {
    expect(maskLabel("ted@2labs.io", false)).toBe("te•••@2•••");
    expect(maskLabel("ted.too@pentanasolutions.com", false)).toBe("te•••@p•••");
    expect(maskLabel("a@b.co", false)).toBe("a•••@b•••");
  });

  it("leaves other labels and unmasked addresses alone", () => {
    expect(maskLabel("ted@2labs.io", true)).toBe("ted@2labs.io");
    expect(maskLabel("work-account", false)).toBe("work-account");
  });
});

describe("modelName", () => {
  it("names a Claude model by family and version", () => {
    expect(modelName("claude-mythos-5-2")).toBe("Mythos 5.2");
    expect(modelName("claude-opus-4-5-20251101")).toBe("Opus 4.5");
  });
  it("leaves other IDs as they are", () => {
    expect(modelName("gemini-3.5-flash-lite")).toBe("gemini-3.5-flash-lite");
  });
});

describe("listOf", () => {
  it("reads as a sentence would", () => {
    expect(listOf([])).toBe("");
    expect(listOf(["A"])).toBe("A");
    expect(listOf(["A", "B"])).toBe("A and B");
    expect(listOf(["A", "B", "C"])).toBe("A, B and C");
  });
});

describe("lifetime", () => {
  it("names a cache lifetime in minutes, then hours", () => {
    expect(lifetime(180)).toBe("3 min");
    expect(lifetime(300)).toBe("5 min");
    expect(lifetime(3600)).toBe("1 h");
    expect(lifetime(43200)).toBe("12 h");
  });
});

describe("dayOf and endOfDay", () => {
  it("round-trip a date field's day through the end of that day", () => {
    const end = endOfDay("2027-01-11");
    expect(dayOf(Date.parse(end))).toBe("2027-01-11");
    expect(new Date(end).getHours()).toBe(23);
    expect(endOfDay("")).toBe("");
  });
});
