import Icon from "./Icon";
import { useEffect, useState } from "react";
import { useStore } from "../store";
import { asError } from "../api";
import { useToast } from "./Toast";
export function countdown(deadline: string | null, now = Date.now()) {
  if (!deadline) return "";
  const seconds = Math.ceil((Date.parse(deadline) - now) / 1000);
  return seconds <= 0
    ? "结算中…"
    : `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
}
export default function ElectionPanel({ roomId }: { roomId: string }) {
  const { state, command } = useStore();
  const s = state.views[roomId]?.snapshot,
    e = s?.election;
  const result = state.results[roomId];
  const [now, setNow] = useState(Date.now()),
    [choice, setChoice] = useState("");
  const [dismissedResult, setDismissedResult] = useState("");
  const toast = useToast();
  const me = state.me?.user_id ?? "";
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);
  useEffect(() => setChoice(""), [e?.id, e?.round]);
  const name = (id: string | null) =>
    s?.members.find((m) => m.user_id === id)?.nickname ?? "成员";
  useEffect(() => {
    if (result)
      toast.show(
        result.outcome === "next_round"
          ? "平票，进入下一轮"
          : `${result.outcome === "random" ? "随机选出所有者" : "当选所有者"} ${name(result.winner_id)}`,
      );
  }, [result]);
  async function submit(type: string, payload: unknown) {
    try {
      await command(type, roomId, payload);
    } catch (error) {
      toast.show(asError(error).message);
      await command("room.resume", roomId).catch(() => {});
    }
  }
  if (!e) {
    if (!result) return null;
    const resultKey = `${result.election_id}:${result.round}:${result.outcome}`;
    if (dismissedResult === resultKey) return null;
    return (
      <section className="election" aria-label="竞选结果">
        <div className="panel-title">
          <strong>
            {result.outcome === "random" ? "随机选出所有者" : "当选所有者"}{" "}
            {name(result.winner_id)}
          </strong>
          <button
            className="icon-button"
            aria-label="关闭竞选结果"
            onClick={() => setDismissedResult(resultKey)}
          >
            <Icon name="close" />
          </button>
        </div>
        <p>
          {result.tally
            .map((t) => `${name(t.candidate_id)} ${t.votes}票`)
            .join(" · ")}
        </p>
      </section>
    );
  }
  return (
    <section className="election" aria-label="所有者竞选">
      <div className="panel-title">
        <strong>
          所有者竞选 ·{" "}
          {e.phase === "nomination"
            ? "报名阶段"
            : e.phase === "voting"
              ? `第 ${e.round} 轮（最多 3 轮）`
              : "等待成员"}
        </strong>
        {e.phase !== "waiting" && <span>{countdown(e.deadline, now)}</span>}
      </div>
      {e.phase === "waiting" ? (
        <p>正在等待成员上线</p>
      ) : e.phase === "nomination" ? (
        <>
          <p>愿意接棒？报名成为新的所有者。</p>
          <p>已报名：{e.candidate_ids.map(name).join("、") || "暂无"}</p>
          <button
            disabled={
              e.candidate_ids.includes(me) ||
              !s?.members.find((m) => m.user_id === me)?.online
            }
            onClick={() =>
              void submit("election.nominate", { election_id: e.id })
            }
          >
            {e.candidate_ids.includes(me) ? "已报名" : "报名"}
          </button>
        </>
      ) : (
        <>
          <p>
            已完成 {e.completed_voter_ids.length}/{e.eligible_voter_ids.length}
          </p>
          {e.my_voted ? (
            <p>你已投票：{e.my_choice ? name(e.my_choice) : "弃权"}</p>
          ) : !e.eligible_voter_ids.includes(me) ? (
            <p>本轮开始后加入，不能参与本轮投票</p>
          ) : (
            <fieldset>
              <legend>选择候选人或弃权</legend>
              {[...e.candidate_ids, ""].map((id) => (
                <label key={id}>
                  <input
                    type="radio"
                    name={`vote-${roomId}`}
                    value={id}
                    checked={choice === id}
                    onChange={() => setChoice(id)}
                  />
                  {id ? name(id) : "弃权"}
                </label>
              ))}
              <button
                onClick={() =>
                  void submit("election.vote", {
                    election_id: e.id,
                    round: e.round,
                    candidate_id: choice || null,
                  })
                }
              >
                投票
              </button>
            </fieldset>
          )}
        </>
      )}
      {result && (
        <p>
          {result.tally
            .map((t) => `${name(t.candidate_id)} ${t.votes}票`)
            .join(" · ")}
        </p>
      )}
    </section>
  );
}
