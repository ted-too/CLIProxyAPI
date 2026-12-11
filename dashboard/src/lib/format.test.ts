import { describe, expect, it } from "vitest";

import { maskLabel } from "./format";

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
