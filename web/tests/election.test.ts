import { it, expect } from "vitest";
import { countdown } from "../src/components/ElectionPanel";
it("waiting has no deadline and elapsed time never advances the phase", () => {
  expect(countdown(null)).toBe("");
  expect(countdown("2000-01-01T00:00:00Z")).toBe("结算中…");
});
