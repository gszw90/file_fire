import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useStore } from "../store";
import { asError } from "../api";
import { useToast } from "./Toast";
import Message from "./Message";
import Icon, { EmptyArt } from "./Icon";
import type { ChatMessage, PendingText } from "../types";
export default function MessageList({
  roomId,
  highlight,
}: {
  roomId: string;
  highlight: number | null;
}) {
  const { state, load, command, dispatch, generation } = useStore();
  const v = state.views[roomId];
  const box = useRef<HTMLDivElement>(null),
    top = useRef<HTMLDivElement>(null),
    bottom = useRef<HTMLDivElement>(null);
  const nearBottom = useRef(true),
    loading = useRef(false),
    anchor = useRef<{ height: number; top: number } | null>(null);
  const [unread, setUnread] = useState(false);
  const previous = useRef(0);
  const toast = useToast();
  const [error, setError] = useState("");
  async function older() {
    if (!v?.has_older || loading.current || !v.messages.length) return;
    loading.current = true;
    if (box.current)
      anchor.current = {
        height: box.current.scrollHeight,
        top: box.current.scrollTop,
      };
    try {
      await load(roomId, { before_seq: v.messages[0].seq }, "messages.older");
      setError("");
    } catch (e) {
      anchor.current = null;
      setError(asError(e).message);
    } finally {
      loading.current = false;
    }
  }
  async function newer() {
    if (!v?.detached || !v.has_newer || loading.current) return;
    loading.current = true;
    try {
      await load(
        roomId,
        { after_seq: v.messages.at(-1)?.seq ?? 0 },
        "messages.newer",
      );
    } catch (e) {
      setError(asError(e).message);
    } finally {
      loading.current = false;
    }
  }
  useEffect(() => {
    const observer = new IntersectionObserver(
      (entries) => {
        for (const entry of entries)
          if (entry.isIntersecting) {
            if (entry.target === top.current) void older();
            else void newer();
          }
      },
      { root: box.current },
    );
    if (top.current) observer.observe(top.current);
    if (bottom.current) observer.observe(bottom.current);
    return () => observer.disconnect();
  }, [
    v?.has_older,
    v?.has_newer,
    v?.messages[0]?.seq,
    v?.messages.at(-1)?.seq,
  ]);
  useLayoutEffect(() => {
    const node = box.current;
    if (!node || !v) return;
    if (anchor.current) {
      node.scrollTop =
        anchor.current.top + node.scrollHeight - anchor.current.height;
      anchor.current = null;
    } else if (v.messages.at(-1)?.seq !== previous.current) {
      if (nearBottom.current && !v.detached) {
        node.scrollTop = node.scrollHeight;
        setUnread(false);
      } else if (previous.current) setUnread(true);
    }
    previous.current = v.messages.at(-1)?.seq ?? 0;
  }, [v?.messages, v?.pending_text]);
  useLayoutEffect(() => {
    if (highlight !== null)
      box.current
        ?.querySelector<HTMLElement>(`[data-seq="${highlight}"]`)
        ?.scrollIntoView({ block: "center", behavior: "instant" });
  }, [highlight, v?.messages]);
  async function latest() {
    if (!v) return;
    try {
      if (v.detached)
        await load(
          roomId,
          { before_seq: v.snapshot.last_message_seq + 1 },
          "messages.window",
          true,
        );
      nearBottom.current = true;
      setUnread(false);
      requestAnimationFrame(() => {
        if (box.current) box.current.scrollTop = box.current.scrollHeight;
      });
    } catch (e) {
      toast.show(asError(e).message);
    }
  }
  async function resend(p: PendingText) {
    const gen = generation(roomId);
    dispatch({
      type: "text.pending",
      roomId,
      pending: { ...p, state: "sending" },
    });
    try {
      const result = await command<{ message: ChatMessage }>(
        "message.send",
        roomId,
        {
          client_message_id: p.client_message_id,
          submission_id: p.submission_id,
          text: p.text,
        },
      );
      dispatch({
        type: "message.created",
        roomId,
        message: result.message,
        generation: gen,
      });
    } catch (e) {
      dispatch({
        type: "text.failed",
        roomId,
        id: p.client_message_id,
        error: asError(e),
        generation: gen,
      });
    }
  }
  return (
    <div className="message-area">
      <div
        className="message-list"
        ref={box}
        role="log"
        aria-label="会话消息"
        aria-live="polite"
        onScroll={() => {
          const node = box.current!;
          nearBottom.current =
            node.scrollHeight - node.scrollTop - node.clientHeight < 80;
          if (nearBottom.current) setUnread(false);
        }}
      >
        <div ref={top} />
        {error && (
          <button className="history-more" onClick={() => void older()}>
            {error}，点击重试
          </button>
        )}
        {v?.has_older && (
          <button className="history-more" onClick={() => void older()}>
            加载更早消息
          </button>
        )}
        {v?.messages.length === 0 && (
          <div className="empty">
            <EmptyArt />
            <h2>这里还没有内容</h2>
            <p>发一条消息，或把文件拖进来。需要别人加入时，点“邀请”。</p>
          </div>
        )}
        {v?.messages.map((message) => (
          <Message
            key={message.id}
            message={message}
            highlight={message.seq === highlight}
          />
        ))}
        {v?.pending_text.map((p) => (
          <div
            className={`pending-message ${p.state}`}
            key={p.client_message_id}
          >
            <p>{p.text}</p>
            <small>
              {p.state === "sending" ? "发送中" : "未送达"}
              {p.state === "failed" && (
                <button className="link-button" onClick={() => void resend(p)}>
                  重发
                </button>
              )}
            </small>
          </div>
        ))}
        <div ref={bottom} />
      </div>
      {(unread || v?.detached) && (
        <button className="new-messages" onClick={() => void latest()}>
          <Icon name="down" />
          {v?.detached ? "回到最新" : "有新消息"}
        </button>
      )}
    </div>
  );
}
