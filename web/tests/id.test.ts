import { afterEach, expect, it, vi } from "vitest";
import { randomId } from "../src/id";

afterEach(() => vi.unstubAllGlobals());

it("generates UUID v4 identifiers without the secure-context-only randomUUID", () => {
 const getRandomValues = vi.fn((bytes: Uint8Array) => bytes.fill(0));
 vi.stubGlobal("crypto", { getRandomValues });
 expect(randomId()).toBe("00000000-0000-4000-8000-000000000000");
 expect(getRandomValues).toHaveBeenCalledOnce();
});

it("generates independent random identifiers with version and variant bits", () => {
 const ids = Array.from({ length: 1000 }, randomId);
 expect(new Set(ids).size).toBe(ids.length);
 for (const id of ids) expect(id).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
});
