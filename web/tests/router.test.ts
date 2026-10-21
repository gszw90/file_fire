import { it, expect } from "vitest";
import { roomIdFromPath } from "../src/App";
it("accepts exactly the room route and safely handles malformed escaped paths", () => {
  expect(roomIdFromPath("/r/room-1")).toBe("room-1");
  expect(roomIdFromPath("/r/a/b")).toBeNull();
  expect(roomIdFromPath("/r/%E0%A4%A")).toBeNull();
  expect(roomIdFromPath("/other")).toBeNull();
});
