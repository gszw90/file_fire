import { ErrorCode } from "../src/errors";
import type { Page, WebSocketRoute } from "@playwright/test";
import type {
  ChatMessage,
  Envelope,
  RoomSnapshot,
  UploadBatch,
} from "../src/types";
export async function mockContract(page: Page) {
  const me = { user_id: "self", nickname: "云杉" };
  let member = true,
    created = false,
    seq = 0,
    invites = 0;
  const messages: ChatMessage[] = [];
  let channel: WebSocketRoute | undefined;
  const commands: Envelope[] = [];
  let failUpload = false,
    busy = false;
  const batches = new Map<string, UploadBatch>();
  const snapshot: RoomSnapshot = {
    room_id: "room-12345678",
    name: "",
    status: "active",
    owner_id: "self",
    owner_online: true,
    last_message_seq: 0,
    members: [
      { ...me, online: true, offline_since: null },
      { user_id: "other", nickname: "松鼠", online: true, offline_since: null },
    ],
    used_bytes: 0,
    max_file_bytes: 10000000,
    max_room_bytes: 20000000,
    uploading_user_ids: [],
    election: null,
  };
  function emit(
    type: string,
    payload: unknown,
    roomId: string | undefined = snapshot.room_id,
  ) {
    channel?.send(
      JSON.stringify({
        v: 1,
        type,
        ...(roomId ? { room_id: roomId } : {}),
        payload,
      }),
    );
  }
  function snap() {
    snapshot.last_message_seq = seq;
    emit("room.snapshot", snapshot);
  }
  function append(text: string): ChatMessage {
    const msg: ChatMessage = {
      id: `message-${++seq}`,
      room_id: snapshot.room_id,
      seq,
      kind: "text",
      sender: { ...me },
      text,
      attachment: null,
      client_message_id: "",
      submission_id: "",
      created_at: new Date().toISOString(),
    };
    messages.push(msg);
    return msg;
  }
  await page.route("**/api/**", async (route) => {
    const request = route.request(),
      url = new URL(request.url()),
      path = url.pathname;
    const ok = (data: unknown, status = 200) =>
      route.fulfill({ status, json: { code: 0, message: "success", data } });
    const error = (code: ErrorCode, retryable = false, status = 403) =>
      route.fulfill({
        status,
        json: { code, message: String(code), data: { retryable, retry_at: null } },
      });
    if (path === "/api/identity") return ok(me);
    if (path === "/api/room")
      return ok({
        rooms:
          created && member
            ? [
                {
                  room_id: snapshot.room_id,
                  name: snapshot.name,
                  owner_id: snapshot.owner_id,
                  online_count: 2,
                  last_message_at: null,
                },
              ]
            : [],
      });
    if (path.endsWith("/invite"))
      return ok(
        {
          url: `${url.origin}/r/${snapshot.room_id}#invite=secret-${++invites}`,
        },
        201,
      );
    if (path.endsWith("/message")) {
      const before = Number(url.searchParams.get("before_seq") ?? Infinity),
        after = Number(url.searchParams.get("after_seq") ?? -1),
        around = Number(url.searchParams.get("around_seq") ?? 0);
      const subset = around
        ? messages.filter((m) => Math.abs(m.seq - around) < 25)
        : messages.filter((m) => m.seq < before && m.seq > after).slice(-50);
      return ok({
        messages: subset,
        has_older: !!subset.length && subset[0].seq > 1,
        has_newer: !!subset.length && subset.at(-1)!.seq < seq,
      });
    }
    if (path.endsWith("/search")) {
      const q = url.searchParams.get("q") ?? "";
      return ok({
        hits: messages
          .filter((m) => m.text.includes(q))
          .map((m) => ({
            seq: m.seq,
            message_id: m.id,
            kind: m.kind,
            sender: m.sender,
            created_at: m.created_at,
            snippet: m.text,
            file_name: null,
          })),
        next_cursor: null,
      });
    }
    if (path.endsWith("/upload") && request.method() === "POST") {
      if (busy) return error(ErrorCode.UploadBusy, false, 409);
      const body = request.postDataJSON();
      const batch: UploadBatch = {
        batch_id: crypto.randomUUID(),
        submission_id: body.submission_id,
        connection_id: body.connection_id,
        items: body.items.map(
          (item: {
            client_message_id: string;
            name: string;
            size_bytes: number;
          }) => ({
            ...item,
            upload_id: crypto.randomUUID(),
            status: "pending",
            message: null,
            error: null,
          }),
        ),
      };
      batches.set(batch.batch_id, batch);
      snapshot.uploading_user_ids = [me.user_id];
      snap();
      return ok(batch, 201);
    }
    const itemPath = /\/upload\/([^/]+)\/items\/([^/]+)/.exec(path);
    if (itemPath) {
      const batch = batches.get(itemPath[1])!,
        item = batch.items.find((i) => i.upload_id === itemPath[2])!;
      if (failUpload) {
        item.status = "failed";
        item.error = {
          code: ErrorCode.DiskFull,
          message: "磁盘不足",
          retryable: false,
          retry_at: null,
        };
        return error(ErrorCode.DiskFull, false, 507);
      }
      const msg = append("");
      msg.client_message_id = item.client_message_id;
      msg.submission_id = batch.submission_id;
      msg.kind = "file";
      msg.attachment = {
        id: "file",
        name: item.name,
        size_bytes: item.size_bytes,
        media_type: "application/octet-stream",
        previewable: false,
        download_path: "/api/room/room-12345678/attachment/file/download",
        preview_path: "",
      };
      item.status = "succeeded";
      item.message = msg;
      emit("message.created", { message: msg });
      snap();
      return ok(item);
    }
    if (path.endsWith("/complete")) {
      snapshot.uploading_user_ids = [];
      snap();
      return ok(null);
    }
    const batchPath = /\/upload\/([^/]+)$/.exec(path);
    if (batchPath) return ok(batches.get(batchPath[1]));
    if (path.endsWith("/download"))
      return route.fulfill({
        body: Buffer.from("original"),
        headers: {
          "Content-Type": "application/octet-stream",
          "Content-Disposition": "attachment; filename=file.bin",
        },
      });
    return error(ErrorCode.NotFound, false, 404);
  });
  await page.routeWebSocket("**/ws", (ws) => {
    channel = ws;
    ws.onMessage((data) => {
      const c = JSON.parse(data.toString()) as Envelope<
        Record<string, unknown>
      >;
      commands.push(c);
      const ack = (payload: unknown = {}) =>
        ws.send(
          JSON.stringify({
            v: 1,
            type: "command.ack",
            request_id: c.request_id,
            room_id: c.room_id,
            payload,
          }),
        );
      const error = (code: ErrorCode) =>
        ws.send(
          JSON.stringify({
            v: 1,
            type: "command.error",
            request_id: c.request_id,
            room_id: c.room_id,
            payload: { code, message: code, retryable: false, retry_at: null },
          }),
        );
      switch (c.type) {
        case "room.create":
          created = true;
          member = true;
          ack({ room_id: snapshot.room_id, invite_url: "unused" });
          snap();
          emit("rooms.changed", {}, undefined);
          break;
        case "room.join":
          if (c.payload.invite_secret === "used") {
            error(ErrorCode.InviteUsed);
            break;
          }
          member = true;
          ack();
          snap();
          break;
        case "room.resume":
          if (!member) {
            error(ErrorCode.NotMember);
            break;
          }
          ack();
          snap();
          break;
        case "user.rename":
          me.nickname = String(c.payload.nickname);
          snapshot.members[0].nickname = me.nickname;
          ack(me);
          emit("user.renamed", me, undefined);
          snap();
          break;
        case "message.send": {
          const msg = append(String(c.payload.text));
          msg.client_message_id = String(c.payload.client_message_id);
          msg.submission_id = String(c.payload.submission_id);
          ack({ message: msg });
          emit("message.created", { message: msg });
          snap();
          break;
        }
        case "room.leave":
          member = false;
          ack();
          emit("member.removed", { reason: "left", retry_at: null });
          break;
        case "room.dissolve":
          member = false;
          ack();
          emit("room.destroyed", { reason: "dissolved" });
          break;
        case "room.rename":
          snapshot.name = String(c.payload.name).trim();
          ack();
          snap();
          emit("rooms.changed", {}, undefined);
          break;
        case "owner.transfer":
          error(ErrorCode.Forbidden);
          break;
        case "election.vote":
          if (snapshot.election) {
            snapshot.election.my_voted = true;
            snapshot.election.my_choice = c.payload.candidate_id as
              string | null;
          }
          ack();
          snap();
          break;
        default:
          ack();
          snap();
      }
    });
    ws.send(
      JSON.stringify({
        v: 1,
        type: "connection.ready",
        payload: { connection_id: "connection-1", user: me },
      }),
    );
  });
  return {
    snapshot,
    commands,
    append,
    snap,
    emit,
    get invites() {
      return invites;
    },
    set failUpload(value: boolean) {
      failUpload = value;
    },
    set busy(value: boolean) {
      busy = value;
    },
    remove() {
      member = false;
      emit("member.removed", {
        reason: "kicked",
        retry_at: "2099-01-01T00:00:00Z",
      });
    },
  };
}
