import { describe, it, expect } from "vitest";
import { initialState, reducer, needsGapFill } from "../src/reducer";
import type { AppState, ChatMessage, RoomSnapshot } from "../src/types";
export const snapshot: RoomSnapshot = {
  room_id: "r",
  name: "",
  status: "active",
  owner_id: "a",
  owner_online: true,
  last_message_seq: 3,
  members: [],
  used_bytes: 0,
  max_file_bytes: 100,
  max_room_bytes: 1000,
  uploading_user_ids: [],
  election: null,
};
const msg = (seq: number): ChatMessage => ({
  id: "m" + seq,
  seq,
  room_id: "r",
  kind: "text",
  sender: { user_id: "a", nickname: "old" },
  text: "hello",
  attachment: null,
  client_message_id: "c" + seq,
  submission_id: "s",
  created_at: new Date().toISOString(),
});
const setup = () =>
  reducer(initialState, { type: "snapshot", roomId: "r", snapshot });
describe("room state", () => {
  it("dedupes, sorts, clears pending, and advances only across contiguous messages", () => {
    let s = setup();
    s = reducer(s, {
      type: "messages.window",
      roomId: "r",
      page: { messages: [msg(1)], has_older: false, has_newer: true },
      initial: true,
    });
    s = reducer(s, {
      type: "text.pending",
      roomId: "r",
      pending: {
        client_message_id: "c3",
        submission_id: "s",
        text: "hello",
        state: "sending",
      },
    });
    s = reducer(s, { type: "message.created", roomId: "r", message: msg(3) });
    expect(needsGapFill(s.views.r)).toBe(true);
    s = reducer(s, { type: "message.created", roomId: "r", message: msg(2) });
    s = reducer(s, { type: "message.created", roomId: "r", message: msg(3) });
    expect(s.views.r.messages.map((m) => m.seq)).toEqual([1, 2, 3]);
    expect(s.views.r.newest_contiguous_seq).toBe(3);
    expect(s.views.r.pending_text).toEqual([]);
  });
  it("replaces snapshots without changing historical nicknames", () => {
    let s = setup();
    s = reducer(s, { type: "message.created", roomId: "r", message: msg(1) });
    s = reducer(s, {
      type: "snapshot",
      roomId: "r",
      snapshot: { ...snapshot, owner_id: "b" },
    });
    expect(s.views.r.snapshot.owner_id).toBe("b");
    expect(s.views.r.messages[0].sender?.nickname).toBe("old");
  });
  it.each(["left", "banned"] as const)(
    "requires a matching join ack after %s and ignores stale HTTP",
    (reason) => {
      let s = setup();
      s = reducer(s, {
        type: "terminal",
        roomId: "r",
        terminal: { kind: "removed", reason, retry_at: null },
      });
      const old = s.generations.r;
      s = reducer(s, { type: "snapshot", roomId: "r", snapshot });
      expect(s.views.r).toBeUndefined();
      s = reducer(s, { type: "join.begin", roomId: "r", requestId: "join" });
      s = reducer(s, {
        type: "join.accepted",
        roomId: "r",
        requestId: "wrong",
      });
      expect(s.terminal.r).toBeDefined();
      s = reducer(s, { type: "join.failed", roomId: "r", requestId: "join" });
      expect(s.terminal.r).toBeDefined();
      s = reducer(s, { type: "join.begin", roomId: "r", requestId: "new" });
      s = reducer(s, { type: "join.accepted", roomId: "r", requestId: "new" });
      s = reducer(s, { type: "snapshot", roomId: "r", snapshot });
      s = reducer(s, {
        type: "messages.older",
        roomId: "r",
        generation: old,
        page: { messages: [msg(1)], has_older: false, has_newer: false },
      });
      expect(s.views.r.messages).toEqual([]);
      expect(s.terminal.r).toBeUndefined();
    },
  );
  it("never reopens destroyed rooms or restores them from an old list", () => {
    let s: AppState = setup();
    s = reducer(s, {
      type: "terminal",
      roomId: "r",
      terminal: { kind: "destroyed" },
    });
    s = reducer(s, { type: "join.begin", roomId: "r", requestId: "j" });
    s = reducer(s, { type: "join.accepted", roomId: "r", requestId: "j" });
    s = reducer(s, {
      type: "rooms.set",
      rooms: [
        {
          room_id: "r",
          name: "",
          owner_id: "a",
          online_count: 1,
          last_message_at: null,
        },
      ],
    });
    expect(s.rooms).toEqual([]);
    expect(s.terminal.r.kind).toBe("destroyed");
  });
  it("discards events from previous connection generations", () => {
    let s = setup();
    s = reducer(s, { type: "connection", status: "open", connectionId: "new" });
    s = reducer(s, {
      type: "message.created",
      roomId: "r",
      generation: 0,
      message: msg(1),
    });
    expect(s.views.r.messages).toEqual([]);
  });
});
it("a late removal can never downgrade a destroyed room", () => {
  let s = setup();
  s = reducer(s, {
    type: "terminal",
    roomId: "r",
    terminal: { kind: "destroyed" },
  });
  s = reducer(s, {
    type: "terminal",
    roomId: "r",
    terminal: { kind: "removed", reason: "kicked", retry_at: null },
  });
  expect(s.terminal.r.kind).toBe("destroyed");
});
it("history confirmation clears a failed pending text after reconnect", () => {
  let s = setup();
  s = reducer(s, {
    type: "text.pending",
    roomId: "r",
    pending: {
      client_message_id: "c1",
      submission_id: "s",
      text: "hello",
      state: "failed",
    },
  });
  s = reducer(s, {
    type: "messages.newer",
    roomId: "r",
    page: { messages: [msg(1)], has_older: false, has_newer: false },
  });
  expect(s.views.r.pending_text).toEqual([]);
});
