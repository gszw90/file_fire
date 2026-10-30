package websocket

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/model"
	"file_fire/internal/storage"

	"gorm.io/gorm"
)

// Room is the in-memory runtime of one room. All fields are guarded by mu,
// which also serialises every state change of the room (SQL included).
type Room struct {
	id   string
	hub  *Hub // shared storage and event delivery
	pick func(int) (int, error)
	mu   sync.Mutex

	subs       map[string]map[*Conn]struct{} // userID → subscribed connections
	graceUntil map[string]time.Time          // users disconnected and still in grace
	batches    map[string]*batch             // batchID → batch (active or finished)
	active     map[string]*batch             // userID → active batch
	reserved   int64                         // bytes reserved by running uploads
	transfers  map[*transfer]struct{}        // open downloads
	writers    sync.WaitGroup                // running upload streams
	destroying bool                          // access refused; set before the persisted status
	notified   bool                          // room.destroyed already sent
	cleaning   bool                          // a cleanup run is in progress
	online     []string                      // online set last notified (sorted user ids)
}

type transfer struct {
	userID string
	cancel context.CancelFunc
}

func newRoom(hub *Hub, roomID string, pick func(int) (int, error)) *Room {
	return &Room{
		id:         roomID,
		pick:       pick,
		hub:        hub,
		subs:       map[string]map[*Conn]struct{}{},
		graceUntil: map[string]time.Time{},
		batches:    map[string]*batch{},
		active:     map[string]*batch{},
		transfers:  map[*transfer]struct{}{},
	}
}

func (room *Room) actualOnline(userID string) bool { return len(room.subs[userID]) > 0 }

// cancelAll aborts every upload and download of the room.
func (room *Room) cancelAll() {
	for _, uploadBatch := range room.active {
		uploadBatch.cancel(room, apperr.ErrRoomDestroyed())
	}
	for download := range room.transfers {
		download.cancel()
	}
}

// cancelUser aborts the uploads and downloads of one user.
func (room *Room) cancelUser(userID string) {
	if uploadBatch := room.active[userID]; uploadBatch != nil {
		uploadBatch.cancel(room, apperr.ErrNotMember())
	}
	for download := range room.transfers {
		if download.userID == userID {
			download.cancel()
		}
	}
}

// AddTransfer registers an open download (rt.mu held, inside WithMember).
// ctx is done when leave, kick or destroy stops it; remove unregisters it.
func (room *Room) AddTransfer(userID string) (ctx context.Context, remove func()) {
	ctx, cancel := context.WithCancel(context.Background())
	download := &transfer{userID: userID, cancel: cancel}
	room.transfers[download] = struct{}{}
	return ctx, func() {
		room.mu.Lock()
		delete(room.transfers, download)
		room.mu.Unlock()
		cancel()
	}
}

// actualOnlineUsers lists users with at least one subscribed connection, sorted.
func (room *Room) actualOnlineUsers(exclude string) []string {
	var out []string
	for userID, connections := range room.subs {
		if len(connections) > 0 && userID != exclude {
			out = append(out, userID)
		}
	}
	slices.Sort(out)
	return out
}

// dropConnBatches ends the connection's active batch and forgets its results.
func (room *Room) dropConnBatches(conn *Conn) {
	if uploadBatch := room.active[conn.UserID]; uploadBatch != nil && uploadBatch.conn == conn {
		uploadBatch.cancel(room, apperr.Err(apperr.ApiErrCodeInvalidConnection, "上传页面已断开"))
	}
	for id, uploadBatch := range room.batches {
		if uploadBatch.conn == conn {
			delete(room.batches, id)
		}
	}
}

// Room commands own their locks and state changes; Hub delivers replies and events.

// create writes room and owner membership in one transaction so no room
// exists without an owner; invitations are issued on request.
func (room *Room) create(ctx context.Context, cmd Cmd) error {
	h := room.hub
	userID := cmd.Conn.UserID
	id := room.id
	room.mu.Lock()
	defer room.mu.Unlock()
	now := h.now()
	err := h.repo.Room.Transaction(ctx, func(tx *gorm.DB) error {
		if err := h.repo.Room.CreateWithTx(ctx, tx, &model.Room{Base: model.Base{ID: id, CreatedAt: now}, OwnerID: userID, Status: model.RoomActive}); err != nil {
			return err
		}
		return h.repo.Member.CreateWithTx(ctx, tx, &model.Member{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: id, UserID: userID, JoinedAt: now})
	})
	if err != nil {
		return err
	}
	if err := room.subscribeLocked(ctx, cmd.Conn); err != nil {
		return err
	}
	h.ack(cmd, id, RoomCreatedPayload{RoomID: id})
	room.broadcastSnapshot(ctx)
	h.roomsChanged(userID)
	return nil
}

// resume subscribes an existing member's connection (idempotent per page).
func (room *Room) resume(ctx context.Context, cmd Cmd) error {
	room.mu.Lock()
	defer room.mu.Unlock()
	if _, err := room.requireMember(ctx, cmd.Conn.UserID); err != nil {
		return err
	}
	return room.resumeLocked(ctx, cmd)
}

func (room *Room) resumeLocked(ctx context.Context, cmd Cmd) error {
	h := room.hub
	if err := room.subscribeLocked(ctx, cmd.Conn); err != nil {
		return err
	}
	h.ack(cmd, room.id, struct{}{})
	room.broadcastSnapshot(ctx)
	return nil
}

// leave removes the caller's membership; all of the caller's pages in the
// room lose access. An owner leaving starts the ownership election.
func (room *Room) leave(ctx context.Context, cmd Cmd) error {
	h := room.hub
	userID := cmd.Conn.UserID
	room.mu.Lock()
	defer room.mu.Unlock()
	roomModel, err := room.requireMember(ctx, userID)
	if err != nil {
		return err
	}
	me, err := h.User(ctx, userID)
	if err != nil {
		return err
	}
	now := h.now()
	var notice dto.ChatMessage
	err = h.repo.Member.Transaction(ctx, func(tx *gorm.DB) error {
		if err := h.repo.Member.DeleteWithTx(ctx, tx, room.id, userID); err != nil {
			return err
		}
		if err := h.repo.Election.MemberGoneWithTx(ctx, tx, room.id, userID); err != nil {
			return err
		}
		var err error
		if notice, err = room.systemMessageTx(ctx, tx, me.Nickname+" 离开了会话"); err != nil {
			return err
		}
		if roomModel.OwnerID == userID {
			// The leaving owner's pages are removed below, so exclude them from "online".
			return room.startElectionTx(ctx, tx, now, userID)
		}
		return nil
	})
	if err != nil {
		return err
	}
	h.ack(cmd, room.id, struct{}{})
	room.removeMemberConnsLocked(userID, h.encode(EvtMemberRemoved, room.id, MemberRemovedPayload{Reason: "left"}))
	room.broadcast(h.encode(EvtMessageCreated, room.id, MessagePayload{Message: notice}))
	room.markEmptyIfNoneOnlineLocked(ctx, now)
	room.advanceElectionLocked(ctx)
	room.broadcastSnapshot(ctx)
	h.roomsChanged(userID)
	return nil
}

// join consumes the invitation and adds the member in one transaction under the
// room lock, so one link admits one person. Members and failures consume
// nothing.
func (room *Room) join(ctx context.Context, cmd Cmd, secret, deviceID string) error {
	h := room.hub
	userID := cmd.Conn.UserID
	dh, err := h.deviceHash(deviceID)
	if err != nil {
		return err
	}
	room.mu.Lock()
	defer room.mu.Unlock()
	roomModel, err := h.repo.Room.Get(ctx, room.id)
	if err != nil {
		return err
	}
	if roomModel == nil {
		return apperr.ErrRoomNotFound()
	}
	if err := room.checkAlive(ctx, roomModel); err != nil {
		return err
	}
	member, err := h.repo.Member.Exists(ctx, room.id, userID)
	if err != nil {
		return err
	}
	if member {
		return room.resumeLocked(ctx, cmd)
	}
	inv, err := h.repo.Invitation.Find(ctx, room.id, model.HashSecret(secret))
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
	if exp, err := h.repo.Ban.ActiveExpiry(ctx, room.id, userID, dh, now); err != nil {
		return err
	} else if exp != nil {
		return bannedErr(*exp)
	}
	text, err := room.joinNotice(ctx, inv.CreatedBy, userID)
	if err != nil {
		return err
	}
	var notice dto.ChatMessage
	err = h.repo.Invitation.Transaction(ctx, func(tx *gorm.DB) error {
		ok, err := h.repo.Invitation.ConsumeWithTx(ctx, tx, &model.Invitation{Base: model.Base{ID: inv.ID}, ConsumedBy: userID, ConsumedAt: model.NullTime(now)})
		if err != nil {
			return err
		}
		if !ok {
			return inviteUsed()
		}
		if err := h.repo.Member.CreateWithTx(ctx, tx, &model.Member{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: room.id, UserID: userID, JoinedAt: now}); err != nil {
			return err
		}
		if err := h.repo.User.SetDeviceHashWithTx(ctx, tx, userID, dh); err != nil {
			return err
		}
		notice, err = room.systemMessageTx(ctx, tx, text)
		return err
	})
	if err != nil {
		return err
	}
	if err := room.resumeLocked(ctx, cmd); err != nil {
		return err
	}
	room.broadcast(h.encode(EvtMessageCreated, room.id, MessagePayload{Message: notice}))
	h.roomsChanged(userID)
	return nil
}

func (room *Room) joinNotice(ctx context.Context, inviterID, userID string) (string, error) {
	inviter, err := room.hub.User(ctx, inviterID)
	if err != nil {
		return "", err
	}
	me, err := room.hub.User(ctx, userID)
	if err != nil {
		return "", err
	}
	return inviter.Nickname + " 邀请 " + me.Nickname + " 加入了会话", nil
}

// sendText is idempotent per client_message_id; another text under the same id
// is a conflict.
func (room *Room) sendText(ctx context.Context, cmd Cmd, clientMessageID, submissionID, text string) error {
	h := room.hub
	if !ValidClientID(clientMessageID) || !ValidClientID(submissionID) {
		return apperr.ErrInvalid("client_message_id/submission_id 需为 1-128 字节")
	}
	if err := validText(text); err != nil {
		return err
	}
	userID := cmd.Conn.UserID
	room.mu.Lock()
	defer room.mu.Unlock()
	if _, err := room.requireMember(ctx, userID); err != nil {
		return err
	}
	prev, err := h.repo.Message.FindByClientID(ctx, room.id, userID, clientMessageID)
	if err != nil {
		return err
	}
	if prev != nil {
		if prev.Kind != model.KindText || prev.Text != text {
			return apperr.ErrIdempotencyConflict()
		}
		h.ack(cmd, room.id, MessagePayload{Message: dto.NewChatMessage(*prev)})
		return nil
	}
	me, err := h.User(ctx, userID)
	if err != nil {
		return err
	}
	message := model.Message{Base: model.Base{ID: model.NewID(), CreatedAt: h.MessageTime()}, RoomID: room.id, Kind: model.KindText,
		SenderUserID: userID, SenderNickname: me.Nickname, Text: text, ClientMessageID: clientMessageID, SubmissionID: submissionID}
	if err := h.repo.Message.Insert(ctx, &message); err != nil {
		return err
	}
	payload := MessagePayload{Message: dto.NewChatMessage(message)}
	h.ack(cmd, room.id, payload)
	room.broadcast(h.encode(EvtMessageCreated, room.id, payload))
	return nil
}

// renameRoom sets the owner-chosen room name; blank clears it so clients
// fall back to the id. Every member's room list refreshes.
func (room *Room) renameRoom(ctx context.Context, cmd Cmd, name string) error {
	h := room.hub
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxRoomNameRunes {
		return apperr.ErrInvalid("会话名称最多 40 个字符")
	}
	room.mu.Lock()
	defer room.mu.Unlock()
	if _, err := room.requireOwner(ctx, cmd.Conn.UserID); err != nil {
		return err
	}
	if err := h.repo.Room.SetName(ctx, room.id, name); err != nil {
		return err
	}
	h.ack(cmd, room.id, struct{}{})
	room.broadcastSnapshot(ctx)
	if members, err := h.repo.Member.UserIDs(ctx, room.id); err == nil {
		h.roomsChanged(members...)
	}
	return nil
}

// kick removes another member, bans them (user and device hash) for one hour
// and revokes all their pages and transfers. Their sent content stays.
func (room *Room) kick(ctx context.Context, cmd Cmd, target string) error {
	h := room.hub
	userID := cmd.Conn.UserID
	room.mu.Lock()
	defer room.mu.Unlock()
	if _, err := room.requireOwner(ctx, userID); err != nil {
		return err
	}
	if target == userID {
		return apperr.ErrInvalid("不能踢出自己")
	}
	ok, err := h.repo.Member.Exists(ctx, room.id, target)
	if err != nil {
		return err
	}
	if !ok {
		return apperr.ErrNotMember()
	}
	owner, err := h.User(ctx, userID)
	if err != nil {
		return err
	}
	kicked, err := h.User(ctx, target)
	if err != nil {
		return err
	}
	now := h.now()
	expires := now.Add(BanDuration)
	var notice dto.ChatMessage
	err = h.repo.Member.Transaction(ctx, func(tx *gorm.DB) error {
		if err := h.repo.Member.DeleteWithTx(ctx, tx, room.id, target); err != nil {
			return err
		}
		if err := h.repo.Ban.CreateWithTx(ctx, tx, &model.Ban{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: room.id, UserID: target, ExpiresAt: expires}); err != nil {
			return err
		}
		var err error
		notice, err = room.systemMessageTx(ctx, tx, owner.Nickname+" 将 "+kicked.Nickname+" 移出了会话")
		return err
	})
	if err != nil {
		return err
	}
	h.ack(cmd, room.id, struct{}{})
	retry := expires.UTC().Truncate(1e6)
	room.removeMemberConnsLocked(target, h.encode(EvtMemberRemoved, room.id, MemberRemovedPayload{Reason: "kicked", RetryAt: &retry}))
	room.broadcast(h.encode(EvtMessageCreated, room.id, MessagePayload{Message: notice}))
	room.broadcastSnapshot(ctx)
	h.roomsChanged(target)
	return nil
}

// deleteAttachment frees room space; only the uploader or the owner may
// do it. The message stays as a system notice so history keeps its seq.
func (room *Room) deleteAttachment(ctx context.Context, cmd Cmd, attachmentID string) error {
	h := room.hub
	userID := cmd.Conn.UserID
	room.mu.Lock()
	defer room.mu.Unlock()
	roomModel, err := room.requireMember(ctx, userID)
	if err != nil {
		return err
	}
	message, err := h.repo.Message.ByAttachment(ctx, room.id, attachmentID)
	if err != nil {
		return err
	}
	if message == nil || message.Attachment == nil {
		return apperr.Err(apperr.ApiErrCodeNotFound, "附件不存在")
	}
	att := message.Attachment
	if att.UploaderUserID != userID && roomModel.OwnerID != userID {
		return apperr.ErrForbidden()
	}
	me, err := h.User(ctx, userID)
	if err != nil {
		return err
	}
	message.Kind, message.Text, message.AttachmentID, message.Attachment = model.KindSystem, me.Nickname+" 删除了文件 "+att.OriginalName, "", nil
	err = h.repo.Message.Transaction(ctx, func(tx *gorm.DB) error {
		if err := h.repo.Message.ToSystemWithTx(ctx, tx, message); err != nil {
			return err
		}
		if err := h.repo.Attachment.DeleteWithTx(ctx, tx, room.id, att.ID); err != nil {
			return err
		}
		return h.repo.Room.AddUsedBytesWithTx(ctx, tx, room.id, -att.SizeBytes)
	})
	if err != nil {
		return err
	}
	// A leftover file has no row and is removed by the startup orphan scan.
	if err := h.files.Remove(storage.AttachmentPath(room.id, att.ID)); err != nil {
		h.log.Error("attachment file remove failed", "room_id", room.id, "attachment_id", att.ID, "err", err)
	}
	updated := dto.NewChatMessage(*message)
	h.ack(cmd, room.id, MessagePayload{Message: updated})
	room.broadcast(h.encode(EvtMessageUpdated, room.id, MessagePayload{Message: updated}))
	room.broadcastSnapshot(ctx)
	return nil
}

// transfer hands ownership to another member with an actual connection.
func (room *Room) transfer(ctx context.Context, cmd Cmd, target string) error {
	h := room.hub
	userID := cmd.Conn.UserID
	room.mu.Lock()
	defer room.mu.Unlock()
	if _, err := room.requireOwner(ctx, userID); err != nil {
		return err
	}
	if target == userID {
		return apperr.ErrInvalid("不能转移给自己")
	}
	ok, err := h.repo.Member.Exists(ctx, room.id, target)
	if err != nil {
		return err
	}
	if !ok || !room.actualOnline(target) {
		return apperr.Err(apperr.ApiErrCodeForbidden, "只能转移给在线的其他成员")
	}
	if err := h.repo.Room.SetOwner(ctx, room.id, target, sql.NullTime{}); err != nil {
		return err
	}
	h.ack(cmd, room.id, struct{}{})
	room.broadcastSnapshot(ctx)
	return nil
}

// dissolve destroys the room immediately (confirmation is a frontend step).
func (room *Room) dissolve(ctx context.Context, cmd Cmd) error {
	h := room.hub
	room.mu.Lock()
	defer room.mu.Unlock()
	if _, err := room.requireOwner(ctx, cmd.Conn.UserID); err != nil {
		return err
	}
	if !room.markDestroyingLocked(ctx) {
		return apperr.Err(apperr.ApiErrCodeStorageUnavailable, "存储暂时不可用")
	}
	h.ack(cmd, room.id, struct{}{})
	room.destroyLocked(ctx, "dissolved")
	return nil
}

// nominate registers the caller (actually online) as a candidate.
func (room *Room) nominate(ctx context.Context, cmd Cmd, electionID string) error {
	h := room.hub
	userID := cmd.Conn.UserID
	room.mu.Lock()
	defer room.mu.Unlock()
	if _, err := room.requireMember(ctx, userID); err != nil {
		return err
	}
	election, err := h.repo.Election.Get(ctx, room.id)
	if err != nil {
		return err
	}
	if election == nil || election.ID != electionID || election.Phase != model.PhaseNomination || !room.open(election) {
		return apperr.Err(apperr.ApiErrCodeElectionStale, "竞选阶段已变化")
	}
	if !room.actualOnline(userID) {
		return apperr.Err(apperr.ApiErrCodeNotEligible, "只有在线成员可以报名")
	}
	if err := h.repo.Election.Nominate(ctx, election.ID, userID, h.now()); err != nil {
		return err
	}
	h.ack(cmd, room.id, struct{}{})
	room.broadcastSnapshot(ctx)
	return nil
}

// vote records one immutable choice per voter per round; nil abstains.
func (room *Room) vote(ctx context.Context, cmd Cmd, electionID string, round int, candidateID *string) error {
	h := room.hub
	userID := cmd.Conn.UserID
	room.mu.Lock()
	defer room.mu.Unlock()
	if _, err := room.requireMember(ctx, userID); err != nil {
		return err
	}
	election, err := h.repo.Election.Get(ctx, room.id)
	if err != nil {
		return err
	}
	if election == nil || election.ID != electionID || election.Phase != model.PhaseVoting || election.Round != round || !room.open(election) {
		return apperr.Err(apperr.ApiErrCodeElectionStale, "竞选阶段或轮次已变化")
	}
	if ok, err := h.repo.Election.IsVoter(ctx, election.ID, round, userID); err != nil {
		return err
	} else if !ok {
		return apperr.Err(apperr.ApiErrCodeNotEligible, "你没有本轮投票资格")
	}
	if voted, _, err := h.repo.Election.VoteOf(ctx, election.ID, round, userID); err != nil {
		return err
	} else if voted {
		return apperr.Err(apperr.ApiErrCodeAlreadyVoted, "本轮已投票")
	}
	choice := ""
	if candidateID != nil {
		if ok, err := h.repo.Election.IsActiveCandidate(ctx, election.ID, *candidateID); err != nil {
			return err
		} else if !ok {
			return apperr.ErrInvalid("候选人无效")
		}
		choice = *candidateID
	}
	if err := h.repo.Election.RecordVote(ctx, model.ElectionVote{
		Base: model.Base{CreatedAt: h.now()}, ElectionID: election.ID, Round: round, VoterID: userID, CandidateID: choice,
	}); err != nil {
		return err
	}
	h.ack(cmd, room.id, struct{}{})
	room.advanceElectionLocked(ctx)
	room.broadcastSnapshot(ctx)
	return nil
}

// checkDeadlines applies whatever deadlines of the room are due. It decides from
// persisted state only, so stale or duplicate timer calls are harmless.
func (room *Room) checkDeadlines(ctx context.Context) {
	h := room.hub
	room.mu.Lock()
	defer room.mu.Unlock()
	roomModel, err := h.repo.Room.Get(ctx, room.id)
	if err != nil || roomModel == nil || roomModel.Status == model.RoomDestroying || room.destroying {
		return
	}
	if h.Expired(roomModel.EmptySince) {
		room.destroyLocked(ctx, "expired")
		return
	}
	now := h.now()
	changed := false
	var lastGrace time.Time
	for userID, until := range room.graceUntil {
		if now.Before(until) || room.actualOnline(userID) {
			continue
		}
		delete(room.graceUntil, userID)
		changed = true
		if until.After(lastGrace) {
			lastGrace = until
		}
		if err := h.repo.Election.MemberGone(ctx, room.id, userID); err != nil {
			h.log.Error("grace processing failed", "room_id", room.id, "err", err)
		}
	}
	if changed {
		room.markEmptyIfNoneOnlineLocked(ctx, lastGrace)
	}
	if roomModel.Status == model.RoomActive && roomModel.OwnerID != "" && !room.actualOnline(roomModel.OwnerID) && roomModel.OwnerOfflineSince.Valid &&
		!now.Before(roomModel.OwnerOfflineSince.Time.Add(h.cfg.OwnerOfflineTimeout)) {
		if err := h.repo.Room.Transaction(ctx, func(tx *gorm.DB) error { return room.startElectionTx(ctx, tx, now, "") }); err != nil {
			h.log.Error("owner timeout failed", "room_id", room.id, "err", err)
		}
		changed = true
	}
	if room.advanceElectionLocked(ctx) {
		changed = true
	}
	if changed {
		room.broadcastSnapshot(ctx)
	}
}

// Ownership election.

// Fixed product rules (FR-045); deliberately not configurable.
const (
	NominationDuration = time.Minute
	VotingDuration     = 5 * time.Minute
	MaxElectionRounds  = 3
	BanDuration        = time.Hour
)

// newElectionTx replaces any election of the room with a fresh one: a one
// minute nomination when someone is actually online, otherwise waiting.
func (room *Room) newElectionTx(ctx context.Context, tx *gorm.DB, now time.Time, exclude string) error {
	if err := room.hub.repo.Election.DeleteByRoomWithTx(ctx, tx, room.id); err != nil {
		return err
	}
	election := model.Election{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: room.id, Phase: model.PhaseWaiting}
	if len(room.actualOnlineUsers(exclude)) > 0 {
		deadline := now.Add(NominationDuration)
		election.Phase, election.Deadline = model.PhaseNomination, model.NullTime(deadline)
		room.hub.schedule(room.id, deadline)
	}
	return room.hub.repo.Election.CreateWithTx(ctx, tx, &election)
}

// startElectionTx revokes the owner and starts succession. exclude is a user
// whose connections are about to be removed (the leaving owner).
func (room *Room) startElectionTx(ctx context.Context, tx *gorm.DB, now time.Time, exclude string) error {
	if err := room.hub.repo.Room.RevokeOwnerWithTx(ctx, tx, room.id); err != nil {
		return err
	}
	return room.newElectionTx(ctx, tx, now, exclude)
}

func (room *Room) restartElection(ctx context.Context) error {
	h := room.hub
	return h.repo.Election.Transaction(ctx, func(tx *gorm.DB) error { return room.newElectionTx(ctx, tx, h.now(), "") })
}

// onActualOnlineLocked: someone came online; a waiting election restarts
// with a new id and a fresh one-minute nomination.
func (room *Room) onActualOnlineLocked(ctx context.Context) error {
	election, err := room.hub.repo.Election.Get(ctx, room.id)
	if err != nil || election == nil || election.Phase != model.PhaseWaiting {
		return err
	}
	return room.restartElection(ctx)
}

// open reports whether the phase deadline has not passed yet.
func (room *Room) open(election *model.Election) bool {
	return election.Deadline.Valid && room.hub.now().Before(election.Deadline.Time)
}

// advanceElectionLocked settles every election step that is due (rt.mu held).
// It is idempotent: stale timer callbacks find nothing to do.
func (room *Room) advanceElectionLocked(ctx context.Context) (changed bool) {
	for range 8 {
		step, err := room.electionStepLocked(ctx)
		if err != nil {
			room.hub.log.Error("election step failed", "room_id", room.id, "err", err)
			return changed
		}
		if !step {
			return changed
		}
		changed = true
	}
	return changed
}

func (room *Room) electionStepLocked(ctx context.Context) (bool, error) {
	h := room.hub
	election, err := h.repo.Election.Get(ctx, room.id)
	if err != nil || election == nil || election.Phase == model.PhaseWaiting {
		return false, err
	}
	if len(room.actualOnlineUsers("")) == 0 {
		return true, room.restartElection(ctx)
	}
	due := election.Deadline.Valid && !room.open(election)
	candidateIDs, err := h.repo.Election.ActiveCandidates(ctx, election.ID)
	if err != nil {
		return false, err
	}
	if election.Phase == model.PhaseNomination {
		if !due {
			return false, nil
		}
		return true, room.settle(ctx, election, candidateIDs, nil)
	}
	waiting, err := h.repo.Election.WaitingVoters(ctx, election.ID, election.Round)
	if err != nil {
		return false, err
	}
	if !due && waiting > 0 && len(candidateIDs) > 1 {
		return false, nil
	}
	tally := make([]dto.TallyEntry, 0, len(candidateIDs))
	for _, candidateID := range candidateIDs {
		entry := dto.TallyEntry{CandidateID: candidateID}
		if entry.Votes, err = h.repo.Election.Votes(ctx, election.ID, election.Round, candidateID); err != nil {
			return false, err
		}
		tally = append(tally, entry)
	}
	return true, room.settle(ctx, election, candidateIDs, tally)
}

// settle ends a nomination (tally nil) or a voting round.
func (room *Room) settle(ctx context.Context, election *model.Election, candidateIDs []string, tally []dto.TallyEntry) error {
	h := room.hub
	online := room.actualOnlineUsers("")
	if len(online) == 0 {
		// Nobody actually online: wait, discarding nominations and votes.
		return room.restartElection(ctx)
	}
	switch {
	case len(candidateIDs) == 0:
		return room.electRandom(ctx, election, online, tally)
	case len(candidateIDs) == 1:
		return room.elect(ctx, election, candidateIDs[0], "elected", tally)
	case tally == nil: // nomination with several candidates: first vote
		return room.startRound(ctx, election, 1, nil, online)
	}
	best, top := 0, []string{}
	for _, entry := range tally {
		switch {
		case entry.Votes > best:
			best, top = entry.Votes, []string{entry.CandidateID}
		case entry.Votes == best && best > 0:
			top = append(top, entry.CandidateID)
		}
	}
	switch {
	case best == 0:
		return room.electRandom(ctx, election, candidateIDs, tally)
	case len(top) == 1:
		return room.elect(ctx, election, top[0], "elected", tally)
	case election.Round >= MaxElectionRounds:
		return room.electRandom(ctx, election, top, tally)
	}
	if err := room.startRound(ctx, election, election.Round+1, top, online); err != nil {
		return err
	}
	room.broadcast(h.encode(EvtElectionResult, room.id, dto.ElectionResult{ElectionID: election.ID, Round: election.Round, Outcome: "next_round", Tally: tally}))
	return nil
}

func (room *Room) electRandom(ctx context.Context, election *model.Election, candidateIDs []string, tally []dto.TallyEntry) error {
	index, err := room.pick(len(candidateIDs))
	if err != nil {
		return fmt.Errorf("pick election winner: %w", err)
	}
	if index < 0 || index >= len(candidateIDs) {
		return fmt.Errorf("invalid election winner index %d for %d candidates", index, len(candidateIDs))
	}
	return room.elect(ctx, election, candidateIDs[index], "random", tally)
}

// startRound freezes the voters (actually online now) for a voting round;
// only the tied candidates advance when keep is non-nil.
func (room *Room) startRound(ctx context.Context, election *model.Election, round int, keep, voters []string) error {
	h := room.hub
	now := h.now()
	deadline := now.Add(VotingDuration)
	err := h.repo.Election.Transaction(ctx, func(tx *gorm.DB) error {
		if keep != nil {
			if err := h.repo.Election.KeepCandidatesWithTx(ctx, tx, election.ID, keep); err != nil {
				return err
			}
		}
		for _, voterID := range voters {
			if err := h.repo.Election.CreateVoterWithTx(ctx, tx, &model.ElectionVoter{Base: model.Base{ID: model.NewID(), CreatedAt: now}, ElectionID: election.ID, Round: round, UserID: voterID, Waiting: true}); err != nil {
				return err
			}
		}
		return h.repo.Election.StartVotingWithTx(ctx, tx, &model.Election{Base: model.Base{ID: election.ID}, Round: round, Deadline: model.NullTime(deadline)})
	})
	h.schedule(room.id, deadline)
	return err
}

// elect hands ownership to winner. A winner in grace keeps its disconnect time,
// so the owner timeout still counts.
func (room *Room) elect(ctx context.Context, election *model.Election, winner, outcome string, tally []dto.TallyEntry) error {
	h := room.hub
	var offline sql.NullTime
	if !room.actualOnline(winner) {
		if member, _ := h.repo.Member.Get(ctx, room.id, winner); member != nil && member.OfflineSince.Valid {
			offline = member.OfflineSince
			h.schedule(room.id, offline.Time.Add(h.cfg.OwnerOfflineTimeout))
		}
	}
	nick := ""
	if userID, err := h.User(ctx, winner); err == nil {
		nick = userID.Nickname
	}
	var msg dto.ChatMessage
	err := h.repo.Room.Transaction(ctx, func(tx *gorm.DB) error {
		if err := h.repo.Room.SetOwnerWithTx(ctx, tx, &model.Room{Base: model.Base{ID: room.id}, OwnerID: winner, OwnerOfflineSince: offline}); err != nil {
			return err
		}
		if err := h.repo.Election.DeleteByRoomWithTx(ctx, tx, room.id); err != nil {
			return err
		}
		var err error
		msg, err = room.systemMessageTx(ctx, tx, nick+" 成为新的所有者")
		return err
	})
	if err != nil {
		return err
	}
	if tally == nil {
		tally = []dto.TallyEntry{}
	}
	room.broadcast(h.encode(EvtElectionResult, room.id, dto.ElectionResult{ElectionID: election.ID, Round: election.Round, Outcome: outcome, WinnerID: &winner, Tally: tally}))
	room.broadcast(h.encode(EvtMessageCreated, room.id, MessagePayload{Message: msg}))
	return nil
}

// systemMessageTx stores a system notice inside an existing transaction.
func (room *Room) systemMessageTx(ctx context.Context, tx *gorm.DB, text string) (dto.ChatMessage, error) {
	message := model.Message{Base: model.Base{ID: model.NewID(), CreatedAt: room.hub.MessageTime()}, RoomID: room.id, Kind: model.KindSystem, Text: text}
	err := room.hub.repo.Message.InsertWithTx(ctx, tx, &message)
	return dto.NewChatMessage(message), err
}

// Destroy, delivery, presence, access, snapshots, upload capacity.
// Callers hold rt.mu, except for cleanup.

// markDestroyingLocked persists the destroying state; from here on every
// access to the room is refused (rt.destroying also covers a failed write).
func (room *Room) markDestroyingLocked(ctx context.Context) bool {
	h := room.hub
	room.destroying = true
	if err := h.repo.Room.MarkDestroying(ctx, room.id); err != nil {
		h.log.Error("room cleanup failed", "room_id", room.id, "stage", "mark", "err", err)
		return false
	}
	return true
}

// destroyLocked revokes access now and deletes in the background, keeping slow
// I/O out of the room lock (rt.mu held).
func (room *Room) destroyLocked(ctx context.Context, reason string) {
	h := room.hub
	if !room.destroying {
		room.markDestroyingLocked(ctx)
	}
	if room.notified {
		return
	}
	room.notified = true
	members, err := h.repo.Member.UserIDs(ctx, room.id)
	if err != nil {
		members = nil
	}
	msg := h.encode(EvtRoomDestroyed, room.id, RoomDestroyedPayload{Reason: reason})
	for userID, connections := range room.subs {
		for conn := range connections {
			h.send(conn, msg)
			room.unsubscribeLocked(conn)
		}
		members = append(members, userID)
	}
	room.graceUntil = map[string]time.Time{}
	room.cancelAll()
	h.roomsChanged(members...)
	go room.cleanup()
}

// cleanup waits for writers, then deletes files before rows: a failure leaves
// the row for the sweeper, not untracked files.
func (room *Room) cleanup() {
	// 销毁清理需要在请求结束后继续。
	ctx := context.Background()

	h := room.hub
	room.mu.Lock()
	if room.cleaning {
		room.mu.Unlock()
		return
	}
	room.cleaning = true
	if !room.destroying {
		room.destroying = true
		room.cancelAll()
	}
	room.mu.Unlock()
	defer func() {
		room.mu.Lock()
		room.cleaning = false
		room.mu.Unlock()
	}()
	room.writers.Wait()
	if err := h.repo.Room.MarkDestroying(ctx, room.id); err != nil {
		h.log.Error("room cleanup failed", "room_id", room.id, "stage", "mark", "err", err)
		return
	}
	if err := h.files.RemoveRoom(room.id); err != nil {
		h.log.Error("room cleanup failed", "room_id", room.id, "stage", "files", "err", err)
		return
	}
	// No foreign keys: every row belonging to the room is removed here.
	err := h.repo.Room.Transaction(ctx, func(tx *gorm.DB) error {
		for _, del := range []func(context.Context, *gorm.DB, string) error{
			h.repo.Election.DeleteByRoomWithTx, h.repo.Message.DeleteByRoomWithTx, h.repo.Attachment.DeleteByRoomWithTx,
			h.repo.Invitation.DeleteByRoomWithTx, h.repo.Ban.DeleteByRoomWithTx, h.repo.Member.DeleteByRoomWithTx, h.repo.Room.DeleteWithTx,
		} {
			if err := del(ctx, tx, room.id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		h.log.Error("room cleanup failed", "room_id", room.id, "stage", "rows", "err", err)
		return
	}
	h.rooms.forget(room.id)
}

// broadcast queues msg to every subscribed connection of the room (rt.mu held).
func (room *Room) broadcast(msg []byte) {
	for _, connections := range room.subs {
		for c := range connections {
			room.hub.send(c, msg)
		}
	}
}

// subscribeLocked adds c to the room (rt.mu held, membership already checked).
// Only a user's first page changes presence; further pages are free.
func (room *Room) subscribeLocked(ctx context.Context, conn *Conn) error {
	h := room.hub
	conn.mu.Lock()
	if conn.closed {
		conn.mu.Unlock()
		return apperr.Err(apperr.ApiErrCodeInvalidConnection, "连接已断开")
	}
	conn.rooms[room.id] = struct{}{}
	conn.mu.Unlock()
	userID := conn.UserID
	wasOnline := room.actualOnline(userID)
	if room.subs[userID] == nil {
		room.subs[userID] = map[*Conn]struct{}{}
	}
	room.subs[userID][conn] = struct{}{}
	if wasOnline {
		return nil
	}
	delete(room.graceUntil, userID)
	if err := h.repo.Member.SetOnline(ctx, room.id, userID); err != nil {
		return err
	}
	if err := h.repo.Room.MarkOnline(ctx, room.id, userID); err != nil {
		return err
	}
	return room.onActualOnlineLocked(ctx)
}

// unsubscribeLocked removes c from the room without presence side effects;
// used when membership itself ends (leave, kick, destroy).
func (room *Room) unsubscribeLocked(conn *Conn) {
	conn.mu.Lock()
	delete(conn.rooms, room.id)
	conn.mu.Unlock()
	if connections := room.subs[conn.UserID]; connections != nil {
		delete(connections, conn)
		if len(connections) == 0 {
			delete(room.subs, conn.UserID)
		}
	}
	room.dropConnBatches(conn)
}

// dropConnLocked 清理断线并报告状态变化。
func (room *Room) dropConnLocked(ctx context.Context, conn *Conn) bool {
	h := room.hub
	userID := conn.UserID
	uploadBatch := room.active[userID]
	snapshotChanged := uploadBatch != nil && uploadBatch.conn == conn
	room.unsubscribeLocked(conn)
	if room.actualOnline(userID) || h.stopping.Load() {
		return snapshotChanged
	}
	now := h.now()
	member, err := h.repo.Member.SetOffline(ctx, room.id, userID, now)
	if err != nil {
		h.log.Error("presence update failed", "room_id", room.id, "err", err)
		return true
	}
	if !member {
		return true
	}
	if err := h.repo.Room.SetOwnerOffline(ctx, room.id, userID, now); err != nil {
		h.log.Error("presence update failed", "room_id", room.id, "err", err)
	}
	room.graceUntil[userID] = now.Add(h.cfg.MemberGracePeriod)
	h.schedule(room.id, room.graceUntil[userID])
	h.schedule(room.id, now.Add(h.cfg.OwnerOfflineTimeout))
	return true
}

// removeMemberConnsLocked ends a user's participation on every page: used
// for leave and kick. Each page receives member.removed.
func (room *Room) removeMemberConnsLocked(userID string, removed []byte) {
	for c := range room.subs[userID] {
		room.hub.send(c, removed)
		room.unsubscribeLocked(c)
	}
	delete(room.graceUntil, userID)
	room.cancelUser(userID)
}

// displayOnline counts the grace period as online so a page reload does not
// make the member flicker offline for everyone else.
func (room *Room) displayOnline(member model.MemberInfo) bool {
	h := room.hub
	if room.actualOnline(member.UserID) {
		return true
	}
	return member.OfflineSince.Valid && h.now().Before(member.OfflineSince.Time.Add(h.cfg.MemberGracePeriod))
}

// markEmptyIfNoneOnlineLocked starts the empty timer when nobody is shown online.
func (room *Room) markEmptyIfNoneOnlineLocked(ctx context.Context, at time.Time) {
	h := room.hub
	members, err := h.repo.Member.List(ctx, room.id)
	if err != nil {
		return
	}
	for _, member := range members {
		if room.displayOnline(member) {
			return
		}
	}
	if err := h.repo.Room.MarkEmpty(ctx, room.id, at); err != nil {
		h.log.Error("empty_since update failed", "room_id", room.id, "err", err)
		return
	}
	h.schedule(room.id, at.Add(h.cfg.EmptyRetention))
}

// requireMember checks, under rt.mu, that the room is usable and userID is a
// member. An expired room is destroyed on access instead of being revived.
func (room *Room) requireMember(ctx context.Context, userID string) (*model.Room, error) {
	h := room.hub
	if room.destroying { // cleanup may be deleting rows without the room lock
		return nil, apperr.ErrRoomDestroyed()
	}
	roomModel, err := h.repo.Room.Get(ctx, room.id)
	if err != nil {
		return nil, err
	}
	if roomModel == nil {
		return nil, apperr.ErrRoomNotFound()
	}
	ok, err := h.repo.Member.Exists(ctx, room.id, userID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apperr.ErrNotMember()
	}
	if err := room.checkAlive(ctx, roomModel); err != nil {
		return nil, err
	}
	return roomModel, nil
}

// checkAlive rejects destroying rooms and destroys expired ones on access.
func (room *Room) checkAlive(ctx context.Context, roomModel *model.Room) error {
	if roomModel.Status == model.RoomDestroying || room.destroying {
		return apperr.ErrRoomDestroyed()
	}
	if room.hub.Expired(roomModel.EmptySince) {
		room.destroyLocked(ctx, "expired")
		return apperr.ErrRoomDestroyed()
	}
	return nil
}

// requireOwner checks, at execution time, that the caller is the current
// owner with an actual connection and that no election is running.
func (room *Room) requireOwner(ctx context.Context, userID string) (*model.Room, error) {
	roomModel, err := room.requireMember(ctx, userID)
	if err != nil {
		return nil, err
	}
	if roomModel.Status == model.RoomElecting {
		return nil, apperr.ErrElecting()
	}
	if roomModel.OwnerID != userID || !room.actualOnline(userID) {
		return nil, apperr.ErrForbidden()
	}
	return roomModel, nil
}

// buildSnapshot returns the shared part of the room snapshot (rt.mu held).
func (room *Room) buildSnapshot(ctx context.Context) (*dto.RoomSnapshot, error) {
	h := room.hub
	roomModel, err := h.repo.Room.Get(ctx, room.id)
	if err != nil || roomModel == nil || roomModel.Status == model.RoomDestroying {
		return nil, err
	}
	members, err := h.repo.Member.List(ctx, room.id)
	if err != nil {
		return nil, err
	}
	snap := &dto.RoomSnapshot{
		RoomID:         room.id,
		Name:           roomModel.Name,
		Status:         roomModel.Status,
		OwnerID:        dto.Ptr(roomModel.OwnerID),
		OwnerOnline:    roomModel.OwnerID != "" && room.actualOnline(roomModel.OwnerID),
		LastMessageSeq: roomModel.LastMessageSeq, UsedBytes: roomModel.UsedBytes,
		MaxFileBytes: h.cfg.MaxFileBytes, MaxRoomBytes: h.cfg.MaxRoomBytes,
		Members:          make([]dto.Member, 0, len(members)),
		UploadingUserIDs: slices.Sorted(maps.Keys(room.active)),
	}
	if snap.UploadingUserIDs == nil {
		snap.UploadingUserIDs = []string{}
	}
	for _, member := range members {
		snap.Members = append(snap.Members, dto.Member{
			UserID: member.UserID, Nickname: member.Nickname,
			Online: room.displayOnline(member), OfflineSince: dto.TimePtr(member.OfflineSince),
		})
	}
	election, err := h.repo.Election.Get(ctx, room.id)
	if err != nil || election == nil {
		return snap, err
	}
	electionState := &dto.ElectionState{ID: election.ID, Phase: election.Phase, Round: election.Round, Deadline: dto.TimePtr(election.Deadline)}
	if electionState.CandidateIDs, err = h.repo.Election.ActiveCandidates(ctx, election.ID); err != nil {
		return nil, err
	}
	if electionState.EligibleVoterIDs, err = h.repo.Election.Voters(ctx, election.ID, election.Round); err != nil {
		return nil, err
	}
	if electionState.CompletedVoterIDs, err = h.repo.Election.CompletedVoters(ctx, election.ID, election.Round); err != nil {
		return nil, err
	}
	snap.Election = electionState
	return snap, nil
}

// broadcastSnapshot sends each subscribed user its own snapshot (rt.mu held).
// It runs without subscribers too: presence changes still reach room lists.
func (room *Room) broadcastSnapshot(ctx context.Context) {
	h := room.hub
	base, err := room.buildSnapshot(ctx)
	if err != nil || base == nil {
		if err != nil {
			h.log.Error("snapshot failed", "room_id", room.id, "err", err)
		}
		return
	}
	room.notifyOnlineChange(base)
	for userID, connections := range room.subs {
		msg := h.encode(EvtRoomSnapshot, room.id, room.personalize(ctx, base, userID))
		for c := range connections {
			h.send(c, msg)
		}
	}
}

// notifyOnlineChange sends rooms.changed to every member when the online set
// changed: room lists show the online count, even on unsubscribed pages.
func (room *Room) notifyOnlineChange(snap *dto.RoomSnapshot) {
	online := []string{}
	for _, member := range snap.Members {
		if member.Online {
			online = append(online, member.UserID)
		}
	}
	slices.Sort(online)
	if room.online != nil && slices.Equal(online, room.online) {
		return
	}
	room.online = online
	members := make([]string, 0, len(snap.Members))
	for _, member := range snap.Members {
		members = append(members, member.UserID)
	}
	room.hub.roomsChanged(members...)
}

// reserveLocked reserves the size before streaming so concurrent uploads cannot
// overshoot the room quota (rt.mu held).
func (room *Room) reserveLocked(roomModel *model.Room, attempt *attempt) *apperr.APIError {
	h := room.hub
	if attempt.size > h.cfg.MaxFileBytes {
		return apperr.ErrFileTooLarge()
	}
	if roomModel.UsedBytes+room.reserved+attempt.size > h.cfg.MaxRoomBytes {
		return apperr.Err(apperr.ApiErrCodeRoomQuotaExceeded, "会话容量已满")
	}
	room.reserved += attempt.size
	attempt.reserved = true
	return nil
}

func (room *Room) findBatch(ctx context.Context, userID, batchID string) (*batch, error) {
	if _, err := room.requireMember(ctx, userID); err != nil {
		return nil, err
	}
	uploadBatch := room.batches[batchID]
	if uploadBatch == nil || uploadBatch.userID != userID {
		return nil, apperr.Err(apperr.ApiErrCodeUploadBatchNotFound, "上传批次不存在，请用原消息标识重新创建")
	}
	return uploadBatch, nil
}

// personalize fills the recipient-only election fields on a copy.
func (room *Room) personalize(ctx context.Context, base *dto.RoomSnapshot, userID string) dto.RoomSnapshot {
	snap := *base
	if base.Election == nil {
		return snap
	}
	election := *base.Election
	var choice string
	election.MyVoted, choice, _ = room.hub.repo.Election.VoteOf(ctx, election.ID, election.Round, userID)
	election.MyChoice = dto.Ptr(choice)
	snap.Election = &election
	return snap
}

// roomMgr keeps one runtime per room id: its lock serialises the room.
type roomMgr struct {
	hub   *Hub
	pick  func(int) (int, error)
	mu    sync.Mutex
	rooms map[string]*Room
}

func newRoomMgr(hub *Hub, pick func(int) (int, error)) *roomMgr {
	if pick == nil {
		pick = cryptoPick
	}
	return &roomMgr{hub: hub, pick: pick, rooms: map[string]*Room{}}
}

func (mgr *roomMgr) get(roomID string) *Room {
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	rt := mgr.rooms[roomID]
	if rt == nil {
		rt = newRoom(mgr.hub, roomID, mgr.pick)
		mgr.rooms[roomID] = rt
	}
	return rt
}

// forget is called once the room's rows are gone.
func (mgr *roomMgr) forget(roomID string) {
	mgr.mu.Lock()
	delete(mgr.rooms, roomID)
	mgr.mu.Unlock()
}

// all copies, so callers lock rooms without holding mu.
func (mgr *roomMgr) all() []*Room {
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	out := make([]*Room, 0, len(mgr.rooms))
	for _, rt := range mgr.rooms {
		out = append(out, rt)
	}
	return out
}

func cryptoPick(candidateCount int) (int, error) {
	if candidateCount <= 0 {
		return 0, fmt.Errorf("candidate count must be positive: %d", candidateCount)
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(candidateCount)))
	if err != nil {
		return 0, fmt.Errorf("random election selection: %w", err)
	}
	return int(v.Int64()), nil
}
