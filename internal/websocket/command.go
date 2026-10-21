package websocket

// command.go holds every WebSocket command: the command table, payload
// decoding, dispatch, replies and each command's logic. Message types and
// payloads are defined in message.go; connection.go moves frames.

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/model"
	"file_fire/internal/repo"
)

const maxTextRunes = 10_000

// Cmd identifies the connection and request a command came from.
type Cmd struct {
	Conn      *Conn
	RequestID string
}

// commands maps each client command to its Hub method. The operator is
// always the connection's user; payload user_id fields only name targets.
var commands = map[string]struct {
	needsRoom bool
	run       func(h *Hub, cmd Cmd, room string, p json.RawMessage) error
}{
	CmdRoomCreate: {false, func(h *Hub, cmd Cmd, _ string, _ json.RawMessage) error {
		return h.CreateRoom(cmd)
	}},
	CmdRoomJoin: {true, func(h *Hub, cmd Cmd, room string, p json.RawMessage) error {
		var v JoinPayload
		if err := decode(p, &v); err != nil || v.InviteSecret == "" {
			return invalid()
		}
		return h.Join(cmd, room, v.InviteSecret, v.DeviceID)
	}},
	CmdRoomResume: {true, func(h *Hub, cmd Cmd, room string, _ json.RawMessage) error {
		return h.Resume(cmd, room)
	}},
	CmdRoomLeave: {true, func(h *Hub, cmd Cmd, room string, _ json.RawMessage) error {
		return h.Leave(cmd, room)
	}},
	CmdMessageSend: {true, func(h *Hub, cmd Cmd, room string, p json.RawMessage) error {
		var v SendTextPayload
		if err := decode(p, &v); err != nil {
			return invalid()
		}
		return h.SendText(cmd, room, v.ClientMessageID, v.SubmissionID, v.Text)
	}},
	CmdUserRename: {false, func(h *Hub, cmd Cmd, _ string, p json.RawMessage) error {
		var v RenamePayload
		if err := decode(p, &v); err != nil {
			return invalid()
		}
		return h.Rename(cmd, v.Nickname)
	}},
	CmdRoomRename: {true, func(h *Hub, cmd Cmd, room string, p json.RawMessage) error {
		var v RoomRenamePayload
		if err := decode(p, &v); err != nil {
			return invalid()
		}
		return h.RenameRoom(cmd, room, v.Name)
	}},
	CmdMemberKick: {true, func(h *Hub, cmd Cmd, room string, p json.RawMessage) error {
		var v UserPayload
		if err := decode(p, &v); err != nil || v.UserID == "" {
			return invalid()
		}
		return h.Kick(cmd, room, v.UserID)
	}},
	CmdOwnerTransfer: {true, func(h *Hub, cmd Cmd, room string, p json.RawMessage) error {
		var v UserPayload
		if err := decode(p, &v); err != nil || v.UserID == "" {
			return invalid()
		}
		return h.Transfer(cmd, room, v.UserID)
	}},
	CmdRoomDissolve: {true, func(h *Hub, cmd Cmd, room string, _ json.RawMessage) error {
		return h.Dissolve(cmd, room)
	}},
	CmdElectionNominate: {true, func(h *Hub, cmd Cmd, room string, p json.RawMessage) error {
		var v NominatePayload
		if err := decode(p, &v); err != nil || v.ElectionID == "" {
			return invalid()
		}
		return h.Nominate(cmd, room, v.ElectionID)
	}},
	CmdElectionVote: {true, func(h *Hub, cmd Cmd, room string, p json.RawMessage) error {
		var v VotePayload
		if err := decode(p, &v); err != nil || v.ElectionID == "" || v.Round == nil || v.CandidateID == nil {
			return invalid()
		}
		var cand *string
		if err := json.Unmarshal(v.CandidateID, &cand); err != nil {
			return invalid()
		}
		return h.Vote(cmd, room, v.ElectionID, *v.Round, cand)
	}},
}

func invalid() error { return apperr.ErrInvalid("命令参数无效") }

// decode requires a JSON object payload.
func decode(p json.RawMessage, v any) error {
	if !bytes.HasPrefix(bytes.TrimSpace(p), []byte("{")) {
		return invalid()
	}
	return json.Unmarshal(p, v)
}

// Dispatch validates the envelope and runs one command; failures are
// answered with command.error carrying the same request_id.
func (h *Hub) Dispatch(conn *Conn, data []byte) {
	var env dto.Envelope
	err := json.Unmarshal(data, &env)
	cmd := Cmd{Conn: conn, RequestID: env.RequestID}
	c, known := commands[env.Type]
	switch {
	case err != nil, env.V != 1, len(env.RequestID) < 1, len(env.RequestID) > 128, !known:
		err = invalid()
	case c.needsRoom && env.RoomID == "":
		err = invalid()
	case env.Payload == nil:
		err = invalid()
	default:
		err = c.run(h, cmd, env.RoomID, env.Payload)
	}
	if err != nil {
		h.replyError(cmd, env.RoomID, err)
	}
}

// replyError queues command.error for a failed command.
func (h *Hub) replyError(cmd Cmd, roomID string, err error) {
	h.send(cmd.Conn, event(EvtCommandError, roomID, cmd.RequestID, apperr.AsAPIError(err)))
}

func (h *Hub) ack(cmd Cmd, roomID string, payload any) {
	h.send(cmd.Conn, event(EvtCommandAck, roomID, cmd.RequestID, payload))
}

// CreateRoom creates a room owned by the caller, its owner membership and the
// first one-time invitation in one transaction.
func (h *Hub) CreateRoom(cmd Cmd) error {
	u := cmd.Conn.UserID
	id := model.NewID()
	rt := h.room(id)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	now := h.now()
	var secret string
	err := h.InTx(func(tx *repo.Repos) error {
		if err := tx.Room.Create(&model.Room{Base: model.Base{ID: id, CreatedAt: now}, OwnerID: u, Status: model.RoomActive}); err != nil {
			return err
		}
		if err := tx.Member.Create(id, u, now); err != nil {
			return err
		}
		secret = model.NewSecret()
		return tx.Invitation.Create(id, model.HashSecret(secret), u, now)
	})
	if err != nil {
		return err
	}
	if err := h.subscribeLocked(rt, cmd.Conn); err != nil {
		return err
	}
	h.ack(cmd, id, RoomCreatedPayload{RoomID: id, InviteURL: h.cfg.InviteURL(id, secret)})
	h.broadcastSnapshot(rt)
	h.roomsChanged(u)
	return nil
}

// Resume subscribes an existing member's connection (idempotent per page).
func (h *Hub) Resume(cmd Cmd, roomID string) error {
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := h.requireMember(rt, cmd.Conn.UserID); err != nil {
		return err
	}
	return h.resumeLocked(rt, cmd)
}

func (h *Hub) resumeLocked(rt *Room, cmd Cmd) error {
	if err := h.subscribeLocked(rt, cmd.Conn); err != nil {
		return err
	}
	h.ack(cmd, rt.id, struct{}{})
	h.broadcastSnapshot(rt)
	return nil
}

// Leave removes the caller's membership; all of the caller's pages in the
// room lose access. An owner leaving starts the ownership election.
func (h *Hub) Leave(cmd Cmd, roomID string) error {
	u := cmd.Conn.UserID
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	r, err := h.requireMember(rt, u)
	if err != nil {
		return err
	}
	now := h.now()
	err = h.InTx(func(tx *repo.Repos) error {
		if err := tx.Member.Delete(rt.id, u); err != nil {
			return err
		}
		if err := tx.Election.MemberGone(rt.id, u); err != nil {
			return err
		}
		if r.OwnerID == u {
			// The leaving owner's pages are removed below, so exclude them from "online".
			return h.startElectionTx(tx, rt, now, u)
		}
		return nil
	})
	if err != nil {
		return err
	}
	h.ack(cmd, rt.id, struct{}{})
	h.removeMemberConnsLocked(rt, u, event(EvtMemberRemoved, rt.id, "", MemberRemovedPayload{Reason: "left"}))
	h.markEmptyIfNoneOnlineLocked(rt, now)
	h.advanceElectionLocked(rt)
	h.broadcastSnapshot(rt)
	h.roomsChanged(u)
	return nil
}

func bannedErr(expires time.Time) *apperr.APIError {
	e := apperr.Err(apperr.ApiErrCodeBanned, "已被移出该会话，暂时不能加入")
	e.RetryAt = &expires
	return e
}

func inviteUsed() error {
	return apperr.Err(apperr.ApiErrCodeInviteUsed, "邀请已使用，请获取新链接")
}

// Join redeems a one-time invitation. Consuming the invitation and inserting
// the member happen in one transaction under the room lock, so concurrent
// use of one link admits exactly one new member. Existing members only
// resume and consume nothing; failed joins consume nothing.
func (h *Hub) Join(cmd Cmd, roomID, secret, deviceID string) error {
	u := cmd.Conn.UserID
	dh, err := h.deviceHash(deviceID)
	if err != nil {
		return err
	}
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	r, err := h.repo.Room.Get(roomID)
	if err != nil {
		return err
	}
	if r == nil {
		return apperr.ErrRoomNotFound()
	}
	if err := h.checkAlive(rt, r); err != nil {
		return err
	}
	member, err := h.repo.Member.Exists(roomID, u)
	if err != nil {
		return err
	}
	if member {
		return h.resumeLocked(rt, cmd)
	}
	inv, err := h.repo.Invitation.Find(roomID, model.HashSecret(secret))
	if err != nil {
		return err
	}
	if inv == nil {
		return apperr.Err(apperr.ApiErrCodeInvalidInvite, "邀请链接无效或已失效")
	}
	if inv.ConsumedBy != "" {
		return inviteUsed()
	}
	now := h.now()
	if exp, err := h.repo.Ban.ActiveExpiry(roomID, u, dh, now); err != nil {
		return err
	} else if exp != nil {
		return bannedErr(*exp)
	}
	err = h.InTx(func(tx *repo.Repos) error {
		ok, err := tx.Invitation.Consume(inv.ID, u, now)
		if err != nil {
			return err
		}
		if !ok {
			return inviteUsed()
		}
		if err := tx.Member.Create(roomID, u, now); err != nil {
			return err
		}
		return tx.User.SetDeviceHash(u, dh)
	})
	if err != nil {
		return err
	}
	if err := h.subscribeLocked(rt, cmd.Conn); err != nil {
		return err
	}
	h.ack(cmd, roomID, struct{}{})
	if me, err := h.User(u); err == nil {
		h.broadcast(rt, event(EvtMemberJoined, roomID, "", MemberJoinedPayload{User: me}))
	}
	h.broadcastSnapshot(rt)
	h.roomsChanged(u)
	return nil
}

// validText rejects blank or over-long text without rewriting it.
func validText(text string) error {
	if strings.TrimSpace(text) == "" {
		return apperr.ErrInvalid("文字不能为空")
	}
	if !utf8.ValidString(text) {
		return apperr.ErrInvalid("文字编码无效")
	}
	if utf8.RuneCountInString(text) > maxTextRunes {
		return apperr.Err(apperr.ApiErrCodeTextTooLong, "文字超过 10000 字")
	}
	return nil
}

// SendText stores a text message. Re-sending the same client_message_id
// returns the original message; a different text for the same key is an
// idempotency conflict.
func (h *Hub) SendText(cmd Cmd, roomID, clientMessageID, submissionID, text string) error {
	if !ValidClientID(clientMessageID) || !ValidClientID(submissionID) {
		return apperr.ErrInvalid("client_message_id/submission_id 需为 1-128 字节")
	}
	if err := validText(text); err != nil {
		return err
	}
	u := cmd.Conn.UserID
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := h.requireMember(rt, u); err != nil {
		return err
	}
	prev, err := h.repo.Message.FindByClientID(roomID, u, clientMessageID)
	if err != nil {
		return err
	}
	if prev != nil {
		if prev.Kind != model.KindText || prev.Text != text {
			return apperr.ErrIdempotencyConflict()
		}
		h.ack(cmd, roomID, MessagePayload{Message: dto.NewChatMessage(*prev)})
		return nil
	}
	me, err := h.User(u)
	if err != nil {
		return err
	}
	m := model.Message{Base: model.Base{ID: model.NewID(), CreatedAt: h.MessageTime()}, RoomID: roomID, Kind: model.KindText,
		SenderUserID: u, SenderNickname: me.Nickname, Text: text, ClientMessageID: clientMessageID, SubmissionID: submissionID}
	if err := h.InTx(func(tx *repo.Repos) error { return tx.Message.Insert(&m) }); err != nil {
		return err
	}
	payload := MessagePayload{Message: dto.NewChatMessage(m)}
	h.ack(cmd, roomID, payload)
	h.broadcast(rt, event(EvtMessageCreated, roomID, "", payload))
	return nil
}

func validNickname(n string) (string, error) {
	n = strings.TrimSpace(n)
	if c := utf8.RuneCountInString(n); c < 1 || c > 64 {
		return "", apperr.ErrInvalid("昵称需为 1-64 个字符")
	}
	return n, nil
}

// ValidClientID checks client message/submission ids: 1..128 opaque bytes.
func ValidClientID(id string) bool { return len(id) >= 1 && len(id) <= 128 }

// Rename changes the nickname; history reads resolve the current sender name.
func (h *Hub) Rename(cmd Cmd, nickname string) error {
	n, err := validNickname(nickname)
	if err != nil {
		return err
	}
	u := cmd.Conn.UserID
	if err := h.repo.User.SetNickname(u, n); err != nil {
		return err
	}
	payload := dto.User{UserID: u, Nickname: n}
	h.ack(cmd, "", payload)
	h.sendUser(u, event(EvtUserRenamed, "", "", payload))
	rooms, err := h.repo.Member.RoomIDs(u)
	if err != nil {
		return nil // rename itself succeeded; snapshots refresh on next change
	}
	for _, id := range rooms {
		rt := h.room(id)
		rt.mu.Lock()
		h.broadcastSnapshot(rt)
		rt.mu.Unlock()
	}
	return nil
}

const maxRoomNameRunes = 40

// RenameRoom sets the owner-chosen room name; blank clears it so clients
// fall back to the id. Every member's room list refreshes.
func (h *Hub) RenameRoom(cmd Cmd, roomID, name string) error {
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxRoomNameRunes {
		return apperr.ErrInvalid("会话名称最多 40 个字符")
	}
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := h.requireOwner(rt, cmd.Conn.UserID); err != nil {
		return err
	}
	if err := h.repo.Room.SetName(roomID, name); err != nil {
		return err
	}
	h.ack(cmd, roomID, struct{}{})
	h.broadcastSnapshot(rt)
	if members, err := h.repo.Member.UserIDs(roomID); err == nil {
		h.roomsChanged(members...)
	}
	return nil
}

// requireOwner checks, at execution time, that the caller is the current
// owner with an actual connection and that no election is running.
func (h *Hub) requireOwner(rt *Room, userID string) (*model.Room, error) {
	r, err := h.requireMember(rt, userID)
	if err != nil {
		return nil, err
	}
	if r.Status == model.RoomElecting {
		return nil, apperr.ErrElecting()
	}
	if r.OwnerID != userID || !rt.actualOnline(userID) {
		return nil, apperr.ErrForbidden()
	}
	return r, nil
}

// Kick removes another member, bans them (user and device hash) for one hour
// and revokes all their pages and transfers. Their sent content stays.
func (h *Hub) Kick(cmd Cmd, roomID, target string) error {
	u := cmd.Conn.UserID
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := h.requireOwner(rt, u); err != nil {
		return err
	}
	if target == u {
		return apperr.ErrInvalid("不能踢出自己")
	}
	ok, err := h.repo.Member.Exists(roomID, target)
	if err != nil {
		return err
	}
	if !ok {
		return apperr.ErrNotMember()
	}
	now := h.now()
	expires := now.Add(BanDuration)
	err = h.InTx(func(tx *repo.Repos) error {
		if err := tx.Member.Delete(roomID, target); err != nil {
			return err
		}
		return tx.Ban.Create(roomID, target, expires, now)
	})
	if err != nil {
		return err
	}
	h.ack(cmd, roomID, struct{}{})
	retry := expires.UTC().Truncate(1e6)
	h.removeMemberConnsLocked(rt, target, event(EvtMemberRemoved, roomID, "", MemberRemovedPayload{Reason: "kicked", RetryAt: &retry}))
	h.broadcastSnapshot(rt)
	h.roomsChanged(target)
	return nil
}

// Transfer hands ownership to another member with an actual connection.
func (h *Hub) Transfer(cmd Cmd, roomID, target string) error {
	u := cmd.Conn.UserID
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := h.requireOwner(rt, u); err != nil {
		return err
	}
	if target == u {
		return apperr.ErrInvalid("不能转移给自己")
	}
	ok, err := h.repo.Member.Exists(roomID, target)
	if err != nil {
		return err
	}
	if !ok || !rt.actualOnline(target) {
		return apperr.Err(apperr.ApiErrCodeForbidden, "只能转移给在线的其他成员")
	}
	if err := h.repo.Room.SetOwner(roomID, target, sql.NullTime{}); err != nil {
		return err
	}
	h.ack(cmd, roomID, struct{}{})
	h.broadcastSnapshot(rt)
	return nil
}

// Dissolve destroys the room immediately (confirmation is a frontend step).
func (h *Hub) Dissolve(cmd Cmd, roomID string) error {
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := h.requireOwner(rt, cmd.Conn.UserID); err != nil {
		return err
	}
	if !h.markDestroyingLocked(rt) {
		return apperr.Err(apperr.ApiErrCodeStorageUnavailable, "存储暂时不可用")
	}
	h.ack(cmd, roomID, struct{}{})
	h.destroyLocked(rt, "dissolved")
	return nil
}

// Nominate registers the caller (actually online) as a candidate.
func (h *Hub) Nominate(cmd Cmd, roomID, electionID string) error {
	u := cmd.Conn.UserID
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := h.requireMember(rt, u); err != nil {
		return err
	}
	e, err := h.repo.Election.Get(roomID)
	if err != nil {
		return err
	}
	if e == nil || e.ID != electionID || e.Phase != model.PhaseNomination || !h.open(e) {
		return apperr.Err(apperr.ApiErrCodeElectionStale, "竞选阶段已变化")
	}
	if !rt.actualOnline(u) {
		return apperr.Err(apperr.ApiErrCodeNotEligible, "只有在线成员可以报名")
	}
	if err := h.repo.Election.Nominate(e.ID, u, h.now()); err != nil {
		return err
	}
	h.ack(cmd, roomID, struct{}{})
	h.broadcastSnapshot(rt)
	return nil
}

// Vote records one immutable choice per voter per round; nil abstains.
func (h *Hub) Vote(cmd Cmd, roomID, electionID string, round int, candidateID *string) error {
	u := cmd.Conn.UserID
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := h.requireMember(rt, u); err != nil {
		return err
	}
	e, err := h.repo.Election.Get(roomID)
	if err != nil {
		return err
	}
	if e == nil || e.ID != electionID || e.Phase != model.PhaseVoting || e.Round != round || !h.open(e) {
		return apperr.Err(apperr.ApiErrCodeElectionStale, "竞选阶段或轮次已变化")
	}
	if ok, err := h.repo.Election.IsVoter(e.ID, round, u); err != nil {
		return err
	} else if !ok {
		return apperr.Err(apperr.ApiErrCodeNotEligible, "你没有本轮投票资格")
	}
	if voted, _, err := h.repo.Election.VoteOf(e.ID, round, u); err != nil {
		return err
	} else if voted {
		return apperr.Err(apperr.ApiErrCodeAlreadyVoted, "本轮已投票")
	}
	if candidateID != nil {
		if ok, err := h.repo.Election.IsActiveCandidate(e.ID, *candidateID); err != nil {
			return err
		} else if !ok {
			return apperr.ErrInvalid("候选人无效")
		}
	}
	choice := ""
	if candidateID != nil {
		choice = *candidateID
	}
	if err := h.InTx(func(tx *repo.Repos) error {
		return tx.Election.RecordVote(e.ID, round, u, choice, h.now())
	}); err != nil {
		return err
	}
	h.ack(cmd, roomID, struct{}{})
	h.advanceElectionLocked(rt)
	h.broadcastSnapshot(rt)
	return nil
}
