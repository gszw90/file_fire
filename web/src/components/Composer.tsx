import { randomId } from "../id";
import { ErrorCode, isCode } from "../errors";
import {
  useEffect,
  useRef,
  useState,
  type ClipboardEvent,
  type DragEvent,
} from "react";
import { useStore } from "../store";
import { asError, ApiError } from "../api";
import { codePointLength, MAX_TEXT, formatBytes } from "../text";
import { pause, runBatch, type DraftAttachment } from "../upload";
import { useToast } from "./Toast";
import Icon from "./Icon";
import { extension } from "./Message";
import type { ChatMessage } from "../types";
export default function Composer({ roomId }: { roomId: string }) {
  const { state, socket, command, dispatch, generation } = useStore();
  const s = state.views[roomId]?.snapshot;
  const [text, setText] = useState("");
  const [drafts, setDrafts] = useState<DraftAttachment[]>([]);
  const current = useRef(drafts);
  current.current = drafts;
  const [dragging, setDragging] = useState(false);
  const [running, setRunning] = useState(false);
  const picker = useRef<HTMLInputElement>(null);
  const controller = useRef<AbortController | null>(null),
    localBusy = useRef(false);
  const textarea = useRef<HTMLTextAreaElement>(null);
  const toast = useToast();
  const urls = useRef(new Set<string>());
  const blocked = !!s?.uploading_user_ids.includes(state.me?.user_id ?? "");
  const connected = state.connection.status === "open";
  const n = codePointLength(text);
  const remaining = Math.max(
    0,
    (s?.max_room_bytes ?? 0) - (s?.used_bytes ?? 0),
  );
  useEffect(
    () => () => {
      controller.current?.abort();
      for (const url of urls.current) URL.revokeObjectURL(url);
      urls.current.clear();
    },
    [],
  );
  function revoke(d: DraftAttachment) {
    if (d.preview_url) {
      URL.revokeObjectURL(d.preview_url);
      urls.current.delete(d.preview_url);
    }
  }
  function add(files: File[]) {
    if (blocked || localBusy.current) {
      toast.show("正在发送附件，请稍后再试");
      return;
    }
    if (remaining <= 0) {
      toast.show("会话容量已满，仍可发送文字");
      return;
    }
    const next = files.map((file) => {
      const preview_url = file.type.startsWith("image/")
        ? URL.createObjectURL(file)
        : undefined;
      if (preview_url) urls.current.add(preview_url);
      return {
        local_id: randomId(),
        client_message_id: randomId(),
        file,
        preview_url,
        state: "draft" as const,
        attempts: 0,
      };
    });
    setDrafts((old) => [...old, ...next]);
  }
  function onPaste(e: ClipboardEvent<HTMLTextAreaElement>) {
    const images = Array.from(e.clipboardData.files).filter((file) =>
      file.type.startsWith("image/"),
    );
    if (images.length) add(images);
  }
  function drop(e: DragEvent) {
    if (!e.dataTransfer.files.length) return;
    e.preventDefault();
    setDragging(false);
    add(Array.from(e.dataTransfer.files));
  }
  async function upload(items: DraftAttachment[], submissionId: string) {
    if (!items.length || localBusy.current) return;
    if (blocked) {
      toast.show("正在发送附件，请稍后再试");
      return;
    }
    if (items.reduce((sum, d) => sum + d.file.size, 0) > remaining) {
      toast.show("会话容量不足");
      return;
    }
    localBusy.current = true;
    setRunning(true);
    const control = new AbortController();
    controller.current = control;
    setDrafts((old) =>
      old.map((d) =>
        items.some((item) => item.local_id === d.local_id)
          ? { ...d, state: "acquiring", error: undefined }
          : d,
      ),
    );
    try {
      await runBatch({
        roomId,
        submissionId,
        items: items.map((d) => ({ ...d, attempts: 0, notice: undefined })),
        signal: control.signal,
        connectionId: async () => {
          for (let i = 0; i < 45 && !socket?.connectionId; i++)
            await pause(1000, control.signal);
          control.signal.throwIfAborted();
          if (!socket?.connectionId)
            throw new ApiError({
              code: ErrorCode.Network,
              message: "连接恢复超时，请重试",
              retryable: false,
            });
          await command("room.resume", roomId);
          return socket.connectionId;
        },
        onChange: (changed, done) => {
          if (control.signal.aborted) return;
          if (done) revoke(changed);
          if (changed.notice) toast.show("正在发送附件，请稍后再试");
          setDrafts((old) =>
            done
              ? old.filter((d) => d.local_id !== changed.local_id)
              : old.map((d) => (d.local_id === changed.local_id ? changed : d)),
          );
        },
      });
    } catch (e) {
      if (!control.signal.aborted) {
        const err = asError(e);
        toast.show(err.message);
        if (isCode(err.code, ErrorCode.RoomDestroyed, ErrorCode.RoomNotFound))
          dispatch({
            type: "terminal",
            roomId,
            terminal: { kind: "destroyed" },
          });
        else if (err.code === ErrorCode.NotMember || err.code === ErrorCode.Banned)
          dispatch({
            type: "terminal",
            roomId,
            terminal: {
              kind: "removed",
              reason: err.code === ErrorCode.Banned ? "banned" : "not_member",
              retry_at: err.retry_at,
            },
          });
      }
    } finally {
      localBusy.current = false;
      setRunning(false);
      if (controller.current === control) controller.current = null;
    }
  }
  function send(withAttachments: boolean) {
    if (!s || !connected || n > MAX_TEXT) return;
    const value = text,
      submission_id = randomId();
    if (value.trim()) {
      const client_message_id = randomId(),
        gen = generation(roomId);
      setText("");
      dispatch({
        type: "text.pending",
        roomId,
        pending: {
          text: value,
          client_message_id,
          submission_id,
          state: "sending",
        },
      });
      void command<{ message: ChatMessage }>("message.send", roomId, {
        text: value,
        client_message_id,
        submission_id,
      }).then(
        (result) =>
          dispatch({
            type: "message.created",
            roomId,
            message: result.message,
            generation: gen,
          }),
        (e) =>
          dispatch({
            type: "text.failed",
            roomId,
            id: client_message_id,
            error: asError(e),
            generation: gen,
          }),
      );
    }
    if (withAttachments) {
      const items = current.current.filter(
        (d) => d.state === "draft" && d.file.size <= s.max_file_bytes,
      );
      void upload(items, submission_id);
    }
    textarea.current?.focus();
  }
  function errorText(d: DraftAttachment) {
    return d.error?.code === ErrorCode.FileTooLarge
      ? `超过单文件上限 ${formatBytes(s?.max_file_bytes ?? 0)}`
      : d.error?.code === ErrorCode.RoomQuotaExceeded
        ? "会话容量不足"
        : d.error?.code === ErrorCode.DiskFull
          ? "服务器磁盘空间不足"
          : d.error?.message;
  }
  return (
    <section
      className={`composer ${dragging ? "dragging" : ""}`}
      aria-label="发送消息"
      onDragOver={(e) => {
        if (e.dataTransfer.types.includes("Files")) {
          e.preventDefault();
          setDragging(true);
        }
      }}
      onDragLeave={() => setDragging(false)}
      onDrop={drop}
    >
      {drafts.length > 0 && (
        <div className="drafts">
          {drafts.map((d) => (
            <div className="draft" key={d.local_id}>
              {d.preview_url ? (
                <img src={d.preview_url} alt={`待发送 ${d.file.name}`} />
              ) : (
                <span className="file-icon" aria-hidden="true">
                  <Icon name="file" />
                  <b>{extension(d.file.name)}</b>
                </span>
              )}
              <div className="attachment-info">
                <strong>{d.file.name}</strong>
                <small>{formatBytes(d.file.size)}</small>
                {d.file.size > (s?.max_file_bytes ?? 0) && (
                  <small role="alert">超过单文件上限</small>
                )}
                {["acquiring", "uploading", "retrying"].includes(d.state) && (
                  <small role="status">正在发送</small>
                )}
                {d.state === "failed" && (
                  <small role="alert">{errorText(d)}</small>
                )}
                {d.notice && <small>正在发送附件，请稍后再试</small>}
              </div>
              {d.state === "failed" && (
                <button
                  disabled={blocked || !connected || running}
                  onClick={() => void upload([d], randomId())}
                >
                  重试
                </button>
              )}
              {["draft", "failed"].includes(d.state) && (
                <button
                  className="icon-button remove"
                  aria-label={`移除 ${d.file.name}`}
                  onClick={() => {
                    revoke(d);
                    setDrafts((old) =>
                      old.filter((item) => item.local_id !== d.local_id),
                    );
                  }}
                >
                  <Icon name="close" />
                </button>
              )}
            </div>
          ))}
        </div>
      )}
      <textarea
        ref={textarea}
        aria-label="消息"
        placeholder="输入消息，或把文件拖到这里"
        rows={1}
        value={text}
        disabled={!connected}
        onChange={(e) => setText(e.target.value)}
        onPaste={onPaste}
        onKeyDown={(e) => {
          if (
            e.key === "Enter" &&
            !e.shiftKey &&
            !e.nativeEvent.isComposing &&
            e.nativeEvent.keyCode !== 229
          ) {
            e.preventDefault();
            send(false);
          }
        }}
      />
      <div className="composer-toolbar">
        <input
          ref={picker}
          className="visually-hidden"
          type="file"
          multiple
          tabIndex={-1}
          aria-label="选择附件文件"
          disabled={!connected || blocked || running || remaining <= 0}
          onChange={(e) => {
            add(Array.from(e.target.files ?? []));
            e.target.value = "";
          }}
        />
        <button
          className="icon-button attach-button"
          onClick={() => picker.current?.click()}
          disabled={!connected || blocked || running || remaining <= 0}
        >
          <Icon name="clip" />
          <span className="label">选择文件</span>
        </button>
        <span
          className={n > MAX_TEXT ? "counter error" : "counter"}
          hidden={n < MAX_TEXT * 0.8}
        >
          {n} / {MAX_TEXT}
        </span>
        <button
          className="primary send"
          onClick={() => send(true)}
          disabled={
            !connected ||
            n > MAX_TEXT ||
            (!text.trim() &&
              !drafts.some(
                (d) =>
                  d.state === "draft" &&
                  d.file.size <= (s?.max_file_bytes ?? 0),
              ))
          }
        >
          <span className="label">发送</span>
          <Icon name="send" />
        </button>
      </div>
      <div className="composer-foot">
        <span>
          单个文件不超过 {formatBytes(s?.max_file_bytes ?? 0)}，会话还可存{" "}
          {formatBytes(remaining)}
        </span>
        <span className="keys">Enter 发送，Shift + Enter 换行</span>
      </div>
    </section>
  );
}
