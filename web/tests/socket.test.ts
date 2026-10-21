import { ErrorCode } from "../src/errors";
import { afterEach, expect, it, vi } from "vitest";
import { Socket } from "../src/socket";
class MockWebSocket {
  static OPEN = 1;
  static instances: MockWebSocket[] = [];
  readyState = 1;
  onmessage: ((e: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  onerror: (() => void) | null = null;
  sent: string[] = [];
  constructor(_url: string) {
    MockWebSocket.instances.push(this);
  }
  send(value: string) {
    this.sent.push(value);
  }
  close() {
    this.onclose?.();
  }
  event(type: string, payload: unknown = {}, request_id?: string) {
    this.onmessage?.({
      data: JSON.stringify({ v: 1, type, payload, request_id }),
    });
  }
}
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  MockWebSocket.instances = [];
});
it("applies a matching join ack synchronously before its next snapshot", async () => {
  vi.stubGlobal("WebSocket", MockWebSocket);
  vi.stubGlobal("location", { protocol: "http:", host: "localhost" });
  const s = new Socket(),
    ws = MockWebSocket.instances[0];
  ws.event("connection.ready", { connection_id: "c" });
  const order: string[] = [];
  s.on((e) => {
    if (e.type === "room.snapshot") order.push("snapshot");
  });
  const pending = s.send(
    "room.join",
    "r",
    {},
    { requestId: "j", onAck: () => order.push("ack") },
  );
  ws.event("command.ack", {}, "j");
  ws.event("room.snapshot", {});
  await pending;
  expect(order).toEqual(["ack", "snapshot"]);
  s.close();
});
it("rejects pending sends on close, reconnects, and ignores old socket events", async () => {
  vi.useFakeTimers();
  vi.stubGlobal("WebSocket", MockWebSocket);
  vi.stubGlobal("location", { protocol: "http:", host: "localhost" });
  const s = new Socket(),
    old = MockWebSocket.instances[0];
  old.event("connection.ready", { connection_id: "old" });
  const pending = s.send("message.send", "r");
  const assertion = expect(pending).rejects.toMatchObject({ code: ErrorCode.Network });
  old.close();
  await assertion;
  await vi.advanceTimersByTimeAsync(1300);
  const next = MockWebSocket.instances[1];
  next.event("connection.ready", { connection_id: "new" });
  old.event("connection.ready", { connection_id: "stale" });
  expect(s.connectionId).toBe("new");
  s.close();
});
