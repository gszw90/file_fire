import { useRef, useState } from "react";
import { useToast } from "./Toast";
import { formatBytes, splitHighlight, senderNickname } from "../text";
import { useStore } from "../store";
import ImagePreview from "./ImagePreview";
import Icon from "./Icon";
import ConfirmDialog from "./ConfirmDialog";
import { asError } from "../api";
import type { ChatMessage } from "../types";
export default function Message({
  message,
  highlight,
}: {
  message: ChatMessage;
  highlight?: boolean;
}) {
  const body = useRef<HTMLParagraphElement>(null);
  const toast = useToast();
  const { state, command } = useStore();
  const [confirming, setConfirming] = useState(false);
  const nickname = senderNickname(message.sender, state.me, state.views[message.room_id]?.snapshot.members);
  async function copy() {
    try {
      await navigator.clipboard.writeText(message.text);
      toast.show("已复制");
    } catch {
      if (body.current) {
        const range = document.createRange();
        range.selectNodeContents(body.current);
        const selection = window.getSelection();
        selection?.removeAllRanges();
        selection?.addRange(range);
      }
      toast.show("复制失败，请选中文字手动复制");
    }
  }
  if (message.kind === "system")
    return (
      <div className="system-message" data-seq={message.seq}>
        {message.text}
      </div>
    );
  const attachment = message.attachment;
  const mine = !!message.sender && message.sender.user_id === state.me?.user_id;
  const canDelete =
    mine || state.views[message.room_id]?.snapshot.owner_id === state.me?.user_id;
  async function remove() {
    setConfirming(false);
    try {
      await command("attachment.delete", message.room_id, {
        attachment_id: attachment!.id,
      });
    } catch (e) {
      toast.show(asError(e).message);
    }
  }
  return (
    <article
      className={`message${mine ? " mine" : ""}${highlight ? " highlight" : ""}`}
      data-seq={message.seq}
      data-message-id={message.id}
      aria-current={highlight ? "true" : undefined}
    >
      <div className="message-avatar" aria-hidden="true">
        {nickname.slice(0, 1) || "?"}
      </div>
      <div className="message-body">
        <div className="message-meta">
          <strong>{nickname}</strong>
          <time dateTime={message.created_at}>
            {new Date(message.created_at).toLocaleTimeString([], {
              hour: "2-digit",
              minute: "2-digit",
            })}
          </time>
        </div>
        {message.kind === "text" ? (
          <div className="bubble">
            <p ref={body}>{message.text}</p>
            <button
              className="copy"
              aria-label="复制"
              onClick={() => void copy()}
            >
              复制
            </button>
          </div>
        ) : (
          attachment && (
            <div className="attachment">
              {message.kind === "image" && attachment.previewable ? (
                <ImagePreview attachment={attachment} />
              ) : (
                <span className="file-icon" aria-hidden="true">
                  <Icon name="file" />
                  <b>{extension(attachment.name)}</b>
                </span>
              )}
              <div className="attachment-info">
                <strong>{attachment.name}</strong>
                <small>{formatBytes(attachment.size_bytes)}</small>
              </div>
              <a className="download" href={attachment.download_path} download>
                <Icon name="down" />
                下载
              </a>
              {canDelete && (
                <button className="download" onClick={() => setConfirming(true)}>
                  删除
                </button>
              )}
              <ConfirmDialog
                open={confirming}
                title="删除文件"
                message={`删除 ${attachment.name} 后所有成员都无法再下载`}
                confirmLabel="删除"
                danger
                onCancel={() => setConfirming(false)}
                onConfirm={() => void remove()}
              />
            </div>
          )
        )}
      </div>
    </article>
  );
}
export function Highlight({ text, query }: { text: string; query: string }) {
  return (
    <>
      {splitHighlight(text, query).map((part, i) =>
        part.match ? <mark key={i}>{part.text}</mark> : part.text,
      )}
    </>
  );
}
export function extension(name: string) {
  const dot = name.lastIndexOf(".");
  return dot > 0 && name.length - dot <= 5 ? name.slice(dot + 1) : "";
}
