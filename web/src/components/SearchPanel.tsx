import Icon from "./Icon";
import { useEffect, useRef, useState } from "react";
import { asError, search } from "../api";
import { useStore } from "../store";
import { codePointLength, senderNickname } from "../text";
import { Highlight } from "./Message";
import type { SearchHit } from "../types";
export default function SearchPanel({
  roomId,
  onJump,
  onClose,
}: {
  roomId: string;
  onJump: (seq: number) => void;
  onClose: () => void;
}) {
  const { generation, state } = useStore();
  const [q, setQ] = useState("");
  const [hits, setHits] = useState<SearchHit[]>([]),
    [cursor, setCursor] = useState<string | null>(null),
    [status, setStatus] = useState(""),
    [done, setDone] = useState(false);
  const request = useRef<AbortController | null>(null);
  const query = useRef(q);
  query.current = q;
  async function fetchHits(value: string, next: string | null = null) {
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    const gen = generation(roomId);
    setStatus("搜索中…");
    try {
      const result = await search(
        roomId,
        value.trim(),
        next,
        controller.signal,
      );
      if (
        controller.signal.aborted ||
        query.current !== value ||
        generation(roomId) !== gen
      )
        return;
      setHits((old) => (next ? [...old, ...result.hits] : result.hits));
      setCursor(result.next_cursor);
      setStatus("");
      setDone(true);
    } catch (e) {
      if (
        !controller.signal.aborted &&
        query.current === value &&
        generation(roomId) === gen
      )
        setStatus(asError(e).message);
    }
  }
  useEffect(() => {
    setHits([]);
    setDone(false);
    setCursor(null);
    if (!q.trim()) {
      setStatus("");
      return;
    }
    if (codePointLength(q.trim()) > 200) {
      setStatus("搜索关键词不能超过 200 字符");
      return;
    }
    const timer = setTimeout(() => void fetchHits(q), 300);
    return () => {
      clearTimeout(timer);
      request.current?.abort();
    };
  }, [q, roomId]);
  return (
    <section
      className="side-panel"
      aria-label="搜索面板"
      onKeyDown={(e) => {
        if (e.key === "Escape") onClose();
      }}
    >
      <div className="panel-title">
        <h2>搜索消息</h2>
        <button className="icon-button" aria-label="关闭搜索" onClick={onClose}>
<Icon name="close" />
</button>
      </div>
      <input
        type="search"
        aria-label="搜索消息"
        placeholder="搜索文字或文件名"
        autoFocus
        value={q}
        onChange={(e) => setQ(e.target.value)}
      />
      {status && <p role="status">{status}</p>}
      {done && !hits.length && <p>没有找到匹配的消息</p>}
      {hits.map((hit) => (
        <button
          className="search-hit"
          key={hit.message_id}
          onClick={() => onJump(hit.seq)}
        >
          <strong>{senderNickname(hit.sender, state.me, state.views[roomId]?.snapshot.members)}</strong>
          <time>{new Date(hit.created_at).toLocaleString()}</time>
          <p>
            <Highlight text={hit.file_name || hit.snippet} query={q.trim()} />
          </p>
        </button>
      ))}
      {cursor && (
        <button onClick={() => void fetchHits(q, cursor)}>加载更多</button>
      )}
      <button onClick={onClose}>返回对话</button>
    </section>
  );
}
