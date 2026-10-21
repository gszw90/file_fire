import Icon from "./Icon";
import { ErrorCode } from "../errors";
import { useState } from "react";
import { useStore } from "../store";
import { asError } from "../api";
import type { Member, RoomSnapshot } from "../types";
import ConfirmDialog from "./ConfirmDialog";
import { useToast } from "./Toast";
export default function MembersPanel({
  snapshot,
  onClose,
}: {
  snapshot: RoomSnapshot;
  onClose: () => void;
}) {
  const { state, command, resumeSnapshot } = useStore();
  const [action, setAction] = useState<{
    kind: "kick" | "transfer";
    member: Member;
  } | null>(null);
  const toast = useToast();
  const canManage =
    state.me?.user_id === snapshot.owner_id &&
    snapshot.status === "active" &&
    snapshot.owner_online;
  async function submit() {
    if (!action) return;
    const selected = action;
    setAction(null);
    try {
      await command(
        selected.kind === "kick" ? "member.kick" : "owner.transfer",
        snapshot.room_id,
        { user_id: selected.member.user_id },
      );
    } catch (e) {
      const err = asError(e);
      let fresh: RoomSnapshot | undefined;
      try {
        fresh = await resumeSnapshot(snapshot.room_id);
      } catch {}
      toast.show(
        selected.kind === "transfer" && err.code === ErrorCode.Forbidden
          ? fresh &&
            fresh.owner_id === state.me?.user_id &&
            fresh.status === "active"
            ? "对方已离线，无法转移"
            : "操作已失效"
          : err.message,
      );
    }
  }
  return (
    <section className="side-panel" aria-label="成员列表">
      <div className="panel-title">
        <h2>成员 · {snapshot.members.length}</h2>
        <button className="icon-button" onClick={onClose} aria-label="关闭成员列表">
<Icon name="close" />
</button>
      </div>
      {snapshot.members.map((member) => (
        <div className="member" key={member.user_id}>
          <span className="avatar">{member.nickname.slice(0, 1)}</span>
          <div>
            <strong>{member.nickname}</strong>
            <small>
              {member.online ? "在线" : "离线"}
              {member.user_id === snapshot.owner_id ? " · 所有者" : ""}
              {member.user_id === state.me?.user_id ? " · 我" : ""}
            </small>
          </div>
          {canManage && member.user_id !== state.me?.user_id && (
            <div className="member-actions">
              <button
                onClick={() => setAction({ kind: "transfer", member })}
                disabled={!member.online}
                title={!member.online ? "对方不在线" : undefined}
              >
                转移所有权
              </button>
              <button
                className="danger-text"
                onClick={() => setAction({ kind: "kick", member })}
              >
                踢出
              </button>
            </div>
          )}
        </div>
      ))}
      <ConfirmDialog
        open={!!action}
        title={action?.kind === "kick" ? "踢出成员" : "转移所有权"}
        message={
          action?.kind === "kick"
            ? "踢出后对方 1 小时内无法重新加入"
            : `将所有权转移给 ${action?.member.nickname ?? ""}？`
        }
        confirmLabel="确认"
        danger={action?.kind === "kick"}
        onCancel={() => setAction(null)}
        onConfirm={() => void submit()}
      />
    </section>
  );
}
