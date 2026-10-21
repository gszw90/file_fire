import { describe, it, expect } from "vitest";
import {
  codePointLength,
  formatBytes,
  splitHighlight,
  MAX_TEXT,
} from "../src/text";
describe("text boundaries", () => {
  it("counts Unicode code points and the exact limit", () => {
    expect(codePointLength("😀a中")).toBe(3);
    expect(codePointLength("😀".repeat(10000))).toBe(MAX_TEXT);
    expect(codePointLength("a".repeat(10001))).toBeGreaterThan(MAX_TEXT);
  });
  it("formats decimal bytes and treats markup literally", () => {
    expect(formatBytes(1e9)).toBe("1 GB");
    expect(splitHighlight("<IMG> img", "img")).toEqual([
      { text: "<", match: false },
      { text: "IMG", match: true },
      { text: "> ", match: false },
      { text: "img", match: true },
    ]);
    expect(splitHighlight("100%_", "%_")[1]).toEqual({
      text: "%_",
      match: true,
    });
  });
});
