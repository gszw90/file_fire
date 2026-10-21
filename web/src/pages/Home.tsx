import { useState } from "react";
import { navigate } from "../App";
import { useStore } from "../store";
import { asError } from "../api";
import { useToast } from "../components/Toast";
import Icon, { HomeArt, RoomToken } from "../components/Icon";
import type { Me } from "../types";
// Rooms show their owner-chosen name; unnamed rooms fall back to the id.
export const roomTitle = (room: { room_id: string; name?: string }) =>
  room.name || `#${room.room_id.slice(0, 8)}`;
export function RoomList({
  current,
  onPick,
}: {
  current?: string;
  onPick?: () => void;
}) {
  const { state } = useStore();
  return (
    <nav className="room-list" aria-label="我的会话">
      <h2>
        我的会话 <span className="count">{state.rooms.length}</span>
      </h2>
      {!state.rooms.length && (
        <p className="muted">还没有会话。创建一个，或打开别人发来的邀请链接。</p>
      )}
      {state.rooms.map((room) => (
        <a
          className="room-link"
          key={room.room_id}
          href={`/r/${room.room_id}`}
          aria-current={room.room_id === current ? "page" : undefined}
          onClick={(e) => {
            e.preventDefault();
            onPick?.();
            navigate(`/r/${room.room_id}`);
          }}
        >
          <RoomToken roomId={room.room_id} name={room.name} />
          <span className="room-link-text">
            <strong>{roomTitle(room)}</strong>
            <small>
              {room.name && `#${room.room_id.slice(0, 8)}，`}
              {room.online_count} 人在线
              {room.owner_id === state.me?.user_id ? "，我是所有者" : ""}
            </small>
          </span>
          <Icon name="chevron" />
        </a>
      ))}
    </nav>
  );
}
export default function Home() {
  const { state, command, refreshRooms } = useStore();
  const toast = useToast();
  const [editing, setEditing] = useState(false),
    [nickname, setNickname] = useState(""),
    [url, setUrl] = useState(""),
    [busy, setBusy] = useState(false);
  async function create() {
    setBusy(true);
    try {
      const room = await command<{ room_id: string }>("room.create");
      navigate(`/r/${room.room_id}`);
    } catch (e) {
      toast.show(asError(e).message);
      await refreshRooms().catch(() => {});
    } finally {
      setBusy(false);
    }
  }
  async function rename() {
    try {
      await command<Me>("user.rename", undefined, { nickname });
      setEditing(false);
    } catch (e) {
      toast.show(asError(e).message);
    }
  }
  function join() {
    try {
      const target = new URL(url.trim(), window.location.origin);
      if (
        target.origin !== window.location.origin ||
        !/^\/r\/[^/]+$/.test(target.pathname) ||
        !new URLSearchParams(target.hash.slice(1)).has("invite")
      )
        throw new Error("请粘贴本站有效邀请链接");
      navigate(target.pathname + target.hash);
    } catch {
      toast.show("请粘贴本站有效邀请链接");
    }
  }
  return (
    <main className="home">
      <section className="hero">
        <HomeArt />
        <h1>分享文件，用完即散</h1>
        <p className="lead">
          创建一个临时会话，把邀请发给需要的人。文字、图片和原文件都在这里传递，会话结束后一并删除。
        </p>
        <button
          className="primary create"
          disabled={busy || state.connection.status !== "open"}
          onClick={() => void create()}
        >
          <Icon name="plus" />
          创建会话
        </button>
        {editing ? (
          <form
            className="nickname-form"
            onSubmit={(e) => {
              e.preventDefault();
              void rename();
            }}
          >
            <input
              aria-label="昵称"
              value={nickname}
              maxLength={80}
              onChange={(e) => setNickname(e.target.value)}
              autoFocus
            />
            <button className="primary" disabled={!nickname.trim()}>
              保存
            </button>
            <button type="button" onClick={() => setEditing(false)}>
              取消
            </button>
          </form>
        ) : (
          <p className="nickname">
            其他人会看到你叫 <strong>{state.me?.nickname ?? "…"}</strong>
            <button
              className="link-button"
              onClick={() => {
                setNickname(state.me?.nickname ?? "");
                setEditing(true);
              }}
            >
              修改昵称
            </button>
          </p>
        )}
        <form
          className="join-link"
          onSubmit={(e) => {
            e.preventDefault();
            join();
          }}
        >
          <label htmlFor="invite-url">已经有邀请？</label>
          <div className="field-row">
            <input
              id="invite-url"
              type="url"
              inputMode="url"
              placeholder="粘贴邀请链接"
              value={url}
              onChange={(e) => setUrl(e.target.value)}
            />
            <button disabled={!url.trim()}>加入</button>
          </div>
        </form>
        <ul className="facts">
          <li>无需注册</li>
          <li>只有持有邀请的人能加入</li>
          <li>文件原样下载，不压缩</li>
        </ul>
      </section>
      <section className="home-rooms">
        <RoomList />
      </section>
    </main>
  );
}
