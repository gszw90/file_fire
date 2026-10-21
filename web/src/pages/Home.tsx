import { useState } from "react";
import { navigate } from "../App";
import { useStore } from "../store";
import { asError } from "../api";
import { useToast } from "../components/Toast";
import type { Me } from "../types";
export function RoomList() {
  const { state } = useStore();
  return (
    <nav aria-label="我的会话">
      <h2>
        我的会话 <span className="count">{state.rooms.length}</span>
      </h2>
      {!state.rooms.length && (
        <p className="muted">还没有会话，创建一个开始分享。</p>
      )}
      {state.rooms.map((room) => (
        <a
          className="room-link"
          key={room.room_id}
          href={`/r/${room.room_id}`}
          onClick={(e) => {
            e.preventDefault();
            navigate(`/r/${room.room_id}`);
          }}
        >
          <span className="room-avatar">#</span>
          <span>
            <strong>{room.room_id.slice(0, 8)}</strong>
            <small>
              {room.online_count} 人在线{" "}
              {room.owner_id === state.me?.user_id ? "· 我是所有者" : ""}
            </small>
          </span>
          <span>↗</span>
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
      const target = new URL(url, window.location.origin);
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
        <div className="eyebrow">轻松分享 · 无需注册</div>
        <h1>
          分享文件，
          <br />
          <span>也分享好心情。</span>
        </h1>
        <p className="lead">
          一个临时空间，容纳文字、图片与文件。
          <br />
          创建会话，发送邀请，和需要的人一起分享。
        </p>
        <div className="nickname">
          你好，<strong>{state.me?.nickname ?? "…"}</strong>
          <button
            className="link-button"
            onClick={() => {
              setNickname(state.me?.nickname ?? "");
              setEditing(true);
            }}
          >
            修改昵称
          </button>
        </div>
        {editing && (
          <form
            className="actions"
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
        )}
        <button
          className="primary create"
          disabled={busy || state.connection.status !== "open"}
          onClick={() => void create()}
        >
          ＋ 创建会话
        </button>
        <p className="fine">只有持有邀请的人可以加入</p>
        <form
          className="join-link"
          onSubmit={(e) => {
            e.preventDefault();
            join();
          }}
        >
          <label htmlFor="invite-url">已经有邀请？</label>
          <div className="actions">
            <input
              id="invite-url"
              type="url"
              placeholder="粘贴邀请链接"
              value={url}
              onChange={(e) => setUrl(e.target.value)}
            />
            <button disabled={!url.trim()}>加入</button>
          </div>
        </form>
      </section>
      <section className="home-rooms">
        <RoomList />
        <div className="privacy-note">
          <span>◇</span>
          <h3>分享此刻，不留负担</h3>
          <p>无需注册 · 私密邀请 · 原文件下载</p>
          <p>会话结束后，消息与文件一并删除。</p>
        </div>
      </section>
    </main>
  );
}
