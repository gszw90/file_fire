import { ErrorCode } from "../errors";
import { useEffect, useRef, useState } from "react";
import { navigate } from "../App";
import { useStore } from "../store";
import { asError } from "../api";
import { RoomList, roomTitle } from "./Home";
import { useToast } from "../components/Toast";
import InviteDialog from "../components/InviteDialog";
import ConfirmDialog from "../components/ConfirmDialog";
import MembersPanel from "../components/MembersPanel";
import MessageList from "../components/MessageList";
import Composer from "../components/Composer";
import SearchPanel from "../components/SearchPanel";
import ElectionPanel from "../components/ElectionPanel";
import Icon, { Flame, RoomToken } from "../components/Icon";
import type { RoomTerminal } from "../types";
function TerminalNotice({ terminal }: { terminal: RoomTerminal }) {
  return (
    <section className="terminal" role="alert">
      <span className="terminal-icon" aria-hidden="true">
        <Flame />
      </span>
      <h1>
        {terminal.kind === "destroyed"
          ? "会话已结束"
          : terminal.reason === "not_member"
            ? "你已不是该会话成员，请获取新的邀请链接"
            : terminal.reason === "left"
              ? "你已离开该会话"
              : "被移出会话"}
      </h1>
      {terminal.kind === "removed" && terminal.retry_at ? (
        <p>最早可重新加入：{new Date(terminal.retry_at).toLocaleString()}</p>
      ) : (
        <p>
          {terminal.kind === "destroyed"
            ? "本次分享已经结束，消息和文件不再可用。"
            : "请获取新的邀请链接。"}
        </p>
      )}
      <button className="primary" onClick={() => navigate("/")}>
        返回首页
      </button>
    </section>
  );
}
export default function Room({
  roomId,
  invite,
}: {
  roomId: string;
  invite?: string;
}) {
  const { state, enter, command, load, generation } = useStore();
  const toast = useToast();
  const [joining, setJoining] = useState(false),
    [notice, setNotice] = useState("");
  const [panel, setPanel] = useState<"members" | "search" | null>(null),
    [showInvite, setShowInvite] = useState(false),
    [confirm, setConfirm] = useState<"leave" | "dissolve" | null>(null),
    [sidebar, setSidebar] = useState(false),
    [highlight, setHighlight] = useState<number | null>(null),
    [rename, setRename] = useState<string | null>(null);
  const attempted = useRef("");
  const owner = useRef<string | null | undefined>(undefined);
  const flash = useRef<ReturnType<typeof setTimeout>>(undefined);
  const view = state.views[roomId],
    snapshot = view?.snapshot,
    terminal = state.terminal[roomId];
  const joinKey =
    roomId +
    ":" +
    (invite ?? "") +
    ":" +
    (state.connection.connection_id ?? "");
  useEffect(() => {
    if (state.connection.status !== "open" || attempted.current === joinKey)
      return;
    attempted.current = joinKey;
    setJoining(true);
    setNotice("");
    void enter(roomId, invite)
      .then(() => {
        if (
          invite &&
          window.location.pathname === `/r/${roomId}` &&
          new URLSearchParams(window.location.hash.slice(1)).get("invite") ===
            invite
        ) {
          history.replaceState(null, "", `/r/${roomId}`);
        }
      })
      .catch((e) => {
        const code = asError(e).code;
        setNotice(
          code === ErrorCode.InviteUsed
            ? "邀请已使用，请获取新链接"
            : code === ErrorCode.InvalidInvite
              ? "邀请链接无效或已失效"
              : asError(e).message,
        );
      })
      .finally(() => setJoining(false));
  }, [joinKey, state.connection.status]);
  useEffect(() => {
    if (
      snapshot &&
      owner.current !== undefined &&
      owner.current !== snapshot.owner_id
    )
      toast.show(
        `${snapshot.members.find((m) => m.user_id === snapshot.owner_id)?.nickname ?? "新成员"} 成为新的所有者`,
      );
    owner.current = snapshot?.owner_id;
  }, [snapshot?.owner_id]);
  useEffect(() => {
    if (terminal?.kind === "removed" && terminal.reason === "left") {
      toast.show("你已离开该会话");
      navigate("/");
    }
  }, [terminal]);
  useEffect(() => () => clearTimeout(flash.current), []);
  async function action() {
    const selected = confirm;
    setConfirm(null);
    try {
      await command(
        selected === "dissolve" ? "room.dissolve" : "room.leave",
        roomId,
      );
    } catch (e) {
      toast.show(asError(e).message);
    }
  }
  async function jump(seq: number) {
    const gen = generation(roomId);
    try {
      if (!view?.messages.some((m) => m.seq === seq))
        await load(roomId, { around_seq: seq }, "messages.window");
      if (gen !== generation(roomId)) return;
      setHighlight(seq);
      clearTimeout(flash.current);
      flash.current = setTimeout(() => setHighlight(null), 3000);
    } catch (e) {
      toast.show(asError(e).message);
    }
  }
  const management =
    snapshot?.owner_id === state.me?.user_id &&
    snapshot?.status === "active" &&
    snapshot.owner_online;
  async function saveName() {
    try {
      await command("room.rename", roomId, { name: rename ?? "" });
      setRename(null);
    } catch (e) {
      toast.show(asError(e).message);
    }
  }
  const ownerName = snapshot?.members.find(
    (m) => m.user_id === snapshot.owner_id,
  )?.nickname;
  return (
    <main className="workspace">
      <aside className={sidebar ? "room-sidebar expanded" : "room-sidebar"}>
        <RoomList current={roomId} onPick={() => setSidebar(false)} />
        <button className="new-room" onClick={() => navigate("/")}>
          <Icon name="plus" />
          创建或加入其他会话
        </button>
      </aside>
      {sidebar && (
        <div
          className="scrim mobile-only"
          aria-hidden="true"
          onClick={() => setSidebar(false)}
        />
      )}
      <section className="chat">
        <header
          className={rename === null ? "room-header" : "room-header renaming"}
        >
          <button
            className="icon-button mobile-only"
            aria-expanded={sidebar}
            onClick={() => setSidebar(!sidebar)}
          >
            <Icon name="menu" />
            <span className="label">会话</span>
          </button>
          <RoomToken roomId={roomId} name={snapshot?.name} />
          <div className="room-heading">
            {rename === null ? (
              <div className="room-title">
                <h1>{roomTitle({ room_id: roomId, name: snapshot?.name })}</h1>
                {snapshot?.name && (
                  <span className="room-id">#{roomId.slice(0, 8)}</span>
                )}
                {management && (
                  <button
                    className="icon-button rename"
                    aria-label="重命名会话"
                    title="重命名会话"
                    onClick={() => setRename(snapshot?.name ?? "")}
                  >
                    <Icon name="edit" />
                  </button>
                )}
              </div>
            ) : (
              <form
                className="room-rename"
                onSubmit={(e) => {
                  e.preventDefault();
                  void saveName();
                }}
              >
                <input
                  aria-label="会话名称"
                  placeholder="给会话起个名字，留空则显示编号"
                  value={rename}
                  maxLength={40}
                  autoFocus
                  onChange={(e) => setRename(e.target.value)}
                  onKeyDown={(e) => e.key === "Escape" && setRename(null)}
                />
                <button className="primary">保存</button>
                <button type="button" onClick={() => setRename(null)}>
                  取消
                </button>
              </form>
            )}
            {snapshot && (
              <p>
                <span className="online-dot" aria-hidden="true" />
                {snapshot.members.filter((m) => m.online).length} 人在线
                {snapshot.owner_id
                  ? `，所有者 ${ownerName ?? "成员"}${snapshot.owner_online ? "" : "（离线）"}`
                  : "，正在选新所有者"}
              </p>
            )}
          </div>
          {snapshot && !terminal && (
            <div className="room-tools">
              <button
                className="icon-button"
                aria-pressed={panel === "search"}
                onClick={() => setPanel(panel === "search" ? null : "search")}
              >
                <Icon name="search" />
                <span className="label">搜索</span>
              </button>
              <button
                className="icon-button"
                aria-pressed={panel === "members"}
                onClick={() => setPanel(panel === "members" ? null : "members")}
              >
                <Icon name="users" />
                <span className="label">成员</span>
              </button>
              <button className="primary invite" onClick={() => setShowInvite(true)}>
                <Icon name="link" />
                <span className="label">邀请</span>
              </button>
              <span className="tool-divider" aria-hidden="true" />
              <button className="quiet" onClick={() => setConfirm("leave")}>
                离开
              </button>
              {management && (
                <button
                  className="quiet danger-text"
                  onClick={() => setConfirm("dissolve")}
                >
                  解散
                </button>
              )}
            </div>
          )}
        </header>
      {joining && (
          <p role="status" className="notice">
            正在加入会话…
          </p>
        )}
        {notice && (
          <p role="alert" className="notice">
            {notice}
          </p>
        )}
        {terminal && !joining ? (
          <TerminalNotice terminal={terminal} />
        ) : snapshot ? (
          <>
            <ElectionPanel roomId={roomId} />
            <MessageList roomId={roomId} highlight={highlight} />
            <Composer roomId={roomId} />
          </>
        ) : (
          !joining && <p className="empty">正在加载会话…</p>
        )}
      </section>
      {snapshot && !terminal && panel === "members" && (
        <MembersPanel snapshot={snapshot} onClose={() => setPanel(null)} />
      )}
      {snapshot && !terminal && panel === "search" && (
        <SearchPanel
          roomId={roomId}
          onJump={(seq) => void jump(seq)}
          onClose={() => setPanel(null)}
        />
      )}
      {showInvite && !terminal && (
        <InviteDialog roomId={roomId} onClose={() => setShowInvite(false)} />
      )}
      <ConfirmDialog
        open={!!confirm}
        title={confirm === "dissolve" ? "解散会话" : "离开会话"}
        message={
          confirm === "dissolve"
            ? "将立即删除所有消息和文件，所有成员退出，无法恢复。"
            : "离开后需要新的邀请链接才能再次加入"
        }
        confirmLabel={confirm === "dissolve" ? "确认解散" : "确认离开"}
        danger
        onCancel={() => setConfirm(null)}
        onConfirm={() => void action()}
      />
    </main>
  );
}
