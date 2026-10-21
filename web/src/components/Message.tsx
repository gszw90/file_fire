import { useRef } from "react";
import { useToast } from "./Toast";
import { formatBytes, splitHighlight, senderNickname } from "../text";
import { useStore } from "../store";
import ImagePreview from "./ImagePreview";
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
  const { state } = useStore();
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
  return (
    <article
      className={`message ${highlight ? "highlight" : ""}`}
      data-seq={message.seq}
      data-message-id={message.id}
      aria-current={highlight ? "true" : undefined}
    >
      <div className="message-avatar">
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
                <span className="file-icon" aria-hidden>
                  ↧
                </span>
              )}
              <div>
                <strong>{attachment.name}</strong>
                <small>{formatBytes(attachment.size_bytes)}</small>
              </div>
              <a href={attachment.download_path} download>
                下载
              </a>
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
