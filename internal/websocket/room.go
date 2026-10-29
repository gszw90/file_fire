package websocket

import (
	"context"
	"crypto/rand"
	"database/sql"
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

	"gorm.io/gorm"
)

// Room is the in-memory runtime of one room. All fields are guarded by mu,
// which also serialises every state change of the room (SQL included).
type Room struct {
	id   string
	hub  *Hub // shared storage and event delivery
	pick func(int) int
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

func newRoom(h *Hub, id string, pick func(int) int) *Room {
	return &Room{
		id:         id,
		pick:       pick,
		hub:        h,
		subs:       map[string]map[*Conn]struct{}{},
		graceUntil: map[string]time.Time{},
		batches:    map[string]*batch{},
		active:     map[string]*batch{},
		transfers:  map[*transfer]struct{}{},
	}
}

func (rt *Room) actualOnline(userID string) bool { return len(rt.subs[userID]) > 0 }

// cancelAll aborts every upload and download of the room.
func (rt *Room) cancelAll() {
	for _, b := range rt.active {
		b.cancel(rt, apperr.ErrRoomDestroyed())
	}
	for t := range rt.transfers {
		t.cancel()
	}
}

// cancelUser aborts the uploads and downloads of one user.
func (rt *Room) cancelUser(userID string) {
	if b := rt.active[userID]; b != nil {
		b.cancel(rt, apperr.ErrNotMember())
	}
	for t := range rt.transfers {
		if t.userID == userID {
			t.cancel()
		}
	}
}

// AddTransfer registers an open download (rt.mu held, inside WithMember).
// ctx is done when leave, kick or destroy stops it; remove unregisters it.
func (rt *Room) AddTransfer(userID string) (ctx context.Context, remove func()) {
	ctx, cancel := context.WithCancel(context.Background())
	t := &transfer{userID: userID, cancel: cancel}
	rt.transfers[t] = struct{}{}
	return ctx, func() {
		rt.mu.Lock()
		delete(rt.transfers, t)
		rt.mu.Unlock()
		cancel()
	}
}

// actualOnlineUsers lists users with at least one subscribed connection, sorted.
func (rt *Room) actualOnlineUsers(exclude string) []string {
	var out []string
	for u, cs := range rt.subs {
		if len(cs) > 0 && u != exclude {
			out = append(out, u)
		}
	}
	slices.Sort(out)
	return out
}

// dropConnBatches ends the connection's active batch and forgets its results.
func (rt *Room) dropConnBatches(c *Conn) {
	if b := rt.active[c.UserID]; b != nil && b.conn == c {
		b.cancel(rt, apperr.Err(apperr.ApiErrCodeInvalidConnection, "上传页面已断开"))
	}
	for id, b := range rt.batches {
		if b.conn == c {
			delete(rt.batches, id)
		}
	}
}

// Room commands own their locks and state changes; Hub delivers replies and events.

// create writes room, owner membership and first invitation in one
// transaction so no room can exist without an owner or a way in.
func (rt *Room) create(ctx context.Context, cmd Cmd) error {
	h := rt.hub
	u := cmd.Conn.UserID
	id := rt.id
	rt.mu.Lock()
	defer rt.mu.Unlock()
	now := h.now()
	var url string
	err := h.repo.Room.Transaction(ctx, func(tx *gorm.DB) error {
		if err := h.repo.Room.CreateWithTx(ctx, tx, &model.Room{Base: model.Base{ID: id, CreatedAt: now}, OwnerID: u, Status: model.RoomActive}); err != nil {
			return err
		}
		if err := h.repo.Member.CreateWithTx(ctx, tx, &model.Member{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: id, UserID: u, JoinedAt: now}); err != nil {
			return err
		}
		var err error
		url, err = h.newInvite(ctx, tx, id, u)
		return err
	})
	if err != nil {
		return err
	}
	if err := rt.subscribeLocked(ctx, cmd.Conn); err != nil {
		return err
	}
	h.ack(cmd, id, RoomCreatedPayload{RoomID: id, InviteURL: url})
	rt.broadcastSnapshot(ctx)
	h.roomsChanged(u)
	return nil
}

// resume subscribes an existing member's connection (idempotent per page).
func (rt *Room) resume(ctx context.Context, cmd Cmd) error {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireMember(ctx, cmd.Conn.UserID); err != nil {
		return err
	}
	return rt.resumeLocked(ctx, cmd)
}

func (rt *Room) resumeLocked(ctx context.Context, cmd Cmd) error {
	h := rt.hub
	if err := rt.subscribeLocked(ctx, cmd.Conn); err != nil {
		return err
	}
	h.ack(cmd, rt.id, struct{}{})
	rt.broadcastSnapshot(ctx)
	return nil
}

// leave removes the caller's membership; all of the caller's pages in the
// room lose access. An owner leaving starts the ownership election.
func (rt *Room) leave(ctx context.Context, cmd Cmd) error {
	h := rt.hub
	u := cmd.Conn.UserID
	rt.mu.Lock()
	defer rt.mu.Unlock()
	r, err := rt.requireMember(ctx, u)
	if err != nil {
		return err
	}
	now := h.now()
	err = h.repo.Member.Transaction(ctx, func(tx *gorm.DB) error {
		if err := h.repo.Member.DeleteWithTx(ctx, tx, rt.id, u); err != nil {
			return err
		}
		if err := h.repo.Election.MemberGoneWithTx(ctx, tx, rt.id, u); err != nil {
			return err
		}
		if r.OwnerID == u {
			// The leaving owner's pages are removed below, so exclude them from "online".
			return rt.startElectionTx(ctx, tx, now, u)
		}
		return nil
	})
	if err != nil {
		return err
	}
	h.ack(cmd, rt.id, struct{}{})
	rt.removeMemberConnsLocked(u, h.encode(EvtMemberRemoved, rt.id, MemberRemovedPayload{Reason: "left"}))
	rt.markEmptyIfNoneOnlineLocked(ctx, now)
	rt.advanceElectionLocked(ctx)
	rt.broadcastSnapshot(ctx)
	h.roomsChanged(u)
	return nil
}

// join consumes the invitation and adds the member in one transaction under the
// room lock, so one link admits one person. Members and failures consume
// nothing.
func (rt *Room) join(ctx context.Context, cmd Cmd, secret, deviceID string) error {
	h := rt.hub
	u := cmd.Conn.UserID
	dh, err := h.deviceHash(deviceID)
	if err != nil {
		return err
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	r, err := h.repo.Room.Get(ctx, rt.id)
	if err != nil {
		return err
	}
	if r == nil {
		return apperr.ErrRoomNotFound()
	}
	if err := rt.checkAlive(ctx, r); err != nil {
		return err
	}
	member, err := h.repo.Member.Exists(ctx, rt.id, u)
	if err != nil {
		return err
	}
	if member {
		return rt.resumeLocked(ctx, cmd)
	}
	inv, err := h.repo.Invitation.Find(ctx, rt.id, model.HashSecret(secret))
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
	if exp, err := h.repo.Ban.ActiveExpiry(ctx, rt.id, u, dh, now); err != nil {
		return err
	} else if exp != nil {
		return bannedErr(*exp)
	}
	err = h.repo.Invitation.Transaction(ctx, func(tx *gorm.DB) error {
		ok, err := h.repo.Invitation.ConsumeWithTx(ctx, tx, &model.Invitation{Base: model.Base{ID: inv.ID}, ConsumedBy: u, ConsumedAt: model.NullTime(now)})
		if err != nil {
			return err
		}
		if !ok {
			return inviteUsed()
		}
		if err := h.repo.Member.CreateWithTx(ctx, tx, &model.Member{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: rt.id, UserID: u, JoinedAt: now}); err != nil {
			return err
		}
		return h.repo.User.SetDeviceHashWithTx(ctx, tx, u, dh)
	})
	if err != nil {
		return err
	}
	if err := rt.resumeLocked(ctx, cmd); err != nil {
		return err
	}
	h.roomsChanged(u)
	return nil
}

// sendText is idempotent per client_message_id; another text under the same id
// is a conflict.
func (rt *Room) sendText(ctx context.Context, cmd Cmd, clientMessageID, submissionID, text string) error {
	h := rt.hub
	if !ValidClientID(clientMessageID) || !ValidClientID(submissionID) {
		return apperr.ErrInvalid("client_message_id/submission_id 需为 1-128 字节")
	}
	if err := validText(text); err != nil {
		return err
	}
	u := cmd.Conn.UserID
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireMember(ctx, u); err != nil {
		return err
	}
	prev, err := h.repo.Message.FindByClientID(ctx, rt.id, u, clientMessageID)
	if err != nil {
		return err
	}
	if prev != nil {
		if prev.Kind != model.KindText || prev.Text != text {
			return apperr.ErrIdempotencyConflict()
		}
		h.ack(cmd, rt.id, MessagePayload{Message: dto.NewChatMessage(*prev)})
		return nil
	}
	me, err := h.User(ctx, u)
	if err != nil {
		return err
	}
	m := model.Message{Base: model.Base{ID: model.NewID(), CreatedAt: h.MessageTime()}, RoomID: rt.id, Kind: model.KindText,
		SenderUserID: u, SenderNickname: me.Nickname, Text: text, ClientMessageID: clientMessageID, SubmissionID: submissionID}
	if err := h.repo.Message.Insert(ctx, &m); err != nil {
		return err
	}
	payload := MessagePayload{Message: dto.NewChatMessage(m)}
	h.ack(cmd, rt.id, payload)
	rt.broadcast(h.encode(EvtMessageCreated, rt.id, payload))
	return nil
}

// renameRoom sets the owner-chosen room name; blank clears it so clients
// fall back to the id. Every member's room list refreshes.
func (rt *Room) renameRoom(ctx context.Context, cmd Cmd, name string) error {
	h := rt.hub
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxRoomNameRunes {
		return apperr.ErrInvalid("会话名称最多 40 个字符")
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireOwner(ctx, cmd.Conn.UserID); err != nil {
		return err
	}
	if err := h.repo.Room.SetName(ctx, rt.id, name); err != nil {
		return err
	}
	h.ack(cmd, rt.id, struct{}{})
	rt.broadcastSnapshot(ctx)
	if members, err := h.repo.Member.UserIDs(ctx, rt.id); err == nil {
		h.roomsChanged(members...)
	}
	return nil
}

// kick removes another member, bans them (user and device hash) for one hour
// and revokes all their pages and transfers. Their sent content stays.
func (rt *Room) kick(ctx context.Context, cmd Cmd, target string) error {
	h := rt.hub
	u := cmd.Conn.UserID
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireOwner(ctx, u); err != nil {
		return err
	}
	if target == u {
		return apperr.ErrInvalid("不能踢出自己")
	}
	ok, err := h.repo.Member.Exists(ctx, rt.id, target)
	if err != nil {
		return err
	}
	if !ok {
		return apperr.ErrNotMember()
	}
	now := h.now()
	expires := now.Add(BanDuration)
	err = h.repo.Member.Transaction(ctx, func(tx *gorm.DB) error {
		if err := h.repo.Member.DeleteWithTx(ctx, tx, rt.id, target); err != nil {
			return err
		}
		return h.repo.Ban.CreateWithTx(ctx, tx, &model.Ban{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: rt.id, UserID: target, ExpiresAt: expires})
	})
	if err != nil {
		return err
	}
	h.ack(cmd, rt.id, struct{}{})
	retry := expires.UTC().Truncate(1e6)
	rt.removeMemberConnsLocked(target, h.encode(EvtMemberRemoved, rt.id, MemberRemovedPayload{Reason: "kicked", RetryAt: &retry}))
	rt.broadcastSnapshot(ctx)
	h.roomsChanged(target)
	return nil
}

// transfer hands ownership to another member with an actual connection.
func (rt *Room) transfer(ctx context.Context, cmd Cmd, target string) error {
	h := rt.hub
	u := cmd.Conn.UserID
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireOwner(ctx, u); err != nil {
		return err
	}
	if target == u {
		return apperr.ErrInvalid("不能转移给自己")
	}
	ok, err := h.repo.Member.Exists(ctx, rt.id, target)
	if err != nil {
		return err
	}
	if !ok || !rt.actualOnline(target) {
		return apperr.Err(apperr.ApiErrCodeForbidden, "只能转移给在线的其他成员")
	}
	if err := h.repo.Room.SetOwner(ctx, rt.id, target, sql.NullTime{}); err != nil {
		return err
	}
	h.ack(cmd, rt.id, struct{}{})
	rt.broadcastSnapshot(ctx)
	return nil
}

// dissolve destroys the room immediately (confirmation is a frontend step).
func (rt *Room) dissolve(ctx context.Context, cmd Cmd) error {
	h := rt.hub
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireOwner(ctx, cmd.Conn.UserID); err != nil {
		return err
	}
	if !rt.markDestroyingLocked(ctx) {
		return apperr.Err(apperr.ApiErrCodeStorageUnavailable, "存储暂时不可用")
	}
	h.ack(cmd, rt.id, struct{}{})
	rt.destroyLocked(ctx, "dissolved")
	return nil
}

// nominate registers the caller (actually online) as a candidate.
func (rt *Room) nominate(ctx context.Context, cmd Cmd, electionID string) error {
	h := rt.hub
	u := cmd.Conn.UserID
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireMember(ctx, u); err != nil {
		return err
	}
	e, err := h.repo.Election.Get(ctx, rt.id)
	if err != nil {
		return err
	}
	if e == nil || e.ID != electionID || e.Phase != model.PhaseNomination || !rt.open(e) {
		return apperr.Err(apperr.ApiErrCodeElectionStale, "竞选阶段已变化")
	}
	if !rt.actualOnline(u) {
		return apperr.Err(apperr.ApiErrCodeNotEligible, "只有在线成员可以报名")
	}
	if err := h.repo.Election.Nominate(ctx, e.ID, u, h.now()); err != nil {
		return err
	}
	h.ack(cmd, rt.id, struct{}{})
	rt.broadcastSnapshot(ctx)
	return nil
}

// vote records one immutable choice per voter per round; nil abstains.
func (rt *Room) vote(ctx context.Context, cmd Cmd, electionID string, round int, candidateID *string) error {
	h := rt.hub
	u := cmd.Conn.UserID
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := rt.requireMember(ctx, u); err != nil {
		return err
	}
	e, err := h.repo.Election.Get(ctx, rt.id)
	if err != nil {
		return err
	}
	if e == nil || e.ID != electionID || e.Phase != model.PhaseVoting || e.Round != round || !rt.open(e) {
		return apperr.Err(apperr.ApiErrCodeElectionStale, "竞选阶段或轮次已变化")
	}
	if ok, err := h.repo.Election.IsVoter(ctx, e.ID, round, u); err != nil {
		return err
	} else if !ok {
		return apperr.Err(apperr.ApiErrCodeNotEligible, "你没有本轮投票资格")
	}
	if voted, _, err := h.repo.Election.VoteOf(ctx, e.ID, round, u); err != nil {
		return err
	} else if voted {
		return apperr.Err(apperr.ApiErrCodeAlreadyVoted, "本轮已投票")
	}
	choice := ""
	if candidateID != nil {
		if ok, err := h.repo.Election.IsActiveCandidate(ctx, e.ID, *candidateID); err != nil {
			return err
		} else if !ok {
			return apperr.ErrInvalid("候选人无效")
		}
		choice = *candidateID
	}
	if err := h.repo.Election.RecordVote(ctx, model.ElectionVote{
		Base: model.Base{CreatedAt: h.now()}, ElectionID: e.ID, Round: round, VoterID: u, CandidateID: choice,
	}); err != nil {
		return err
	}
	h.ack(cmd, rt.id, struct{}{})
	rt.advanceElectionLocked(ctx)
	rt.broadcastSnapshot(ctx)
	return nil
}

// checkDeadlines applies whatever deadlines of the room are due. It decides from
// persisted state only, so stale or duplicate timer calls are harmless.
func (rt *Room) checkDeadlines(ctx context.Context) {
	h := rt.hub
	rt.mu.Lock()
	defer rt.mu.Unlock()
	r, err := h.repo.Room.Get(ctx, rt.id)
	if err != nil || r == nil || r.Status == model.RoomDestroying || rt.destroying {
		return
	}
	if h.Expired(r.EmptySince) {
		rt.destroyLocked(ctx, "expired")
		return
	}
	now := h.now()
	changed := false
	var lastGrace time.Time
	for u, until := range rt.graceUntil {
		if now.Before(until) || rt.actualOnline(u) {
			continue
		}
		delete(rt.graceUntil, u)
		changed = true
		if until.After(lastGrace) {
			lastGrace = until
		}
		if err := h.repo.Election.MemberGone(ctx, rt.id, u); err != nil {
			h.log.Error("grace processing failed", "room_id", rt.id, "err", err)
		}
	}
	if changed {
		rt.markEmptyIfNoneOnlineLocked(ctx, lastGrace)
	}
	if r.Status == model.RoomActive && r.OwnerID != "" && !rt.actualOnline(r.OwnerID) && r.OwnerOfflineSince.Valid &&
		!now.Before(r.OwnerOfflineSince.Time.Add(h.cfg.OwnerOfflineTimeout)) {
		if err := h.repo.Room.Transaction(ctx, func(tx *gorm.DB) error { return rt.startElectionTx(ctx, tx, now, "") }); err != nil {
			h.log.Error("owner timeout failed", "room_id", rt.id, "err", err)
		}
		changed = true
	}
	if rt.advanceElectionLocked(ctx) {
		changed = true
	}
	if changed {
		rt.broadcastSnapshot(ctx)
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
func (rt *Room) newElectionTx(ctx context.Context, tx *gorm.DB, now time.Time, exclude string) error {
	if err := rt.hub.repo.Election.DeleteByRoomWithTx(ctx, tx, rt.id); err != nil {
		return err
	}
	e := model.Election{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: rt.id, Phase: model.PhaseWaiting}
	if len(rt.actualOnlineUsers(exclude)) > 0 {
		deadline := now.Add(NominationDuration)
		e.Phase, e.Deadline = model.PhaseNomination, model.NullTime(deadline)
		rt.hub.schedule(rt.id, deadline)
	}
	return rt.hub.repo.Election.CreateWithTx(ctx, tx, &e)
}

// startElectionTx revokes the owner and starts succession. exclude is a user
// whose connections are about to be removed (the leaving owner).
func (rt *Room) startElectionTx(ctx context.Context, tx *gorm.DB, now time.Time, exclude string) error {
	if err := rt.hub.repo.Room.RevokeOwnerWithTx(ctx, tx, rt.id); err != nil {
		return err
	}
	return rt.newElectionTx(ctx, tx, now, exclude)
}

func (rt *Room) restartElection(ctx context.Context) error {
	h := rt.hub
	return h.repo.Election.Transaction(ctx, func(tx *gorm.DB) error { return rt.newElectionTx(ctx, tx, h.now(), "") })
}

// onActualOnlineLocked: someone came online; a waiting election restarts
// with a new id and a fresh one-minute nomination.
func (rt *Room) onActualOnlineLocked(ctx context.Context) error {
	e, err := rt.hub.repo.Election.Get(ctx, rt.id)
	if err != nil || e == nil || e.Phase != model.PhaseWaiting {
		return err
	}
	return rt.restartElection(ctx)
}

// open reports whether the phase deadline has not passed yet.
func (rt *Room) open(e *model.Election) bool {
	return e.Deadline.Valid && rt.hub.now().Before(e.Deadline.Time)
}

// advanceElectionLocked settles every election step that is due (rt.mu held).
// It is idempotent: stale timer callbacks find nothing to do.
func (rt *Room) advanceElectionLocked(ctx context.Context) (changed bool) {
	for range 8 {
		step, err := rt.electionStepLocked(ctx)
		if err != nil {
			rt.hub.log.Error("election step failed", "room_id", rt.id, "err", err)
			return changed
		}
		if !step {
			return changed
		}
		changed = true
	}
	return changed
}

func (rt *Room) electionStepLocked(ctx context.Context) (bool, error) {
	h := rt.hub
	e, err := h.repo.Election.Get(ctx, rt.id)
	if err != nil || e == nil || e.Phase == model.PhaseWaiting {
		return false, err
	}
	if len(rt.actualOnlineUsers("")) == 0 {
		return true, rt.restartElection(ctx)
	}
	due := e.Deadline.Valid && !rt.open(e)
	cands, err := h.repo.Election.ActiveCandidates(ctx, e.ID)
	if err != nil {
		return false, err
	}
	if e.Phase == model.PhaseNomination {
		if !due {
			return false, nil
		}
		return true, rt.settle(ctx, e, cands, nil)
	}
	waiting, err := h.repo.Election.WaitingVoters(ctx, e.ID, e.Round)
	if err != nil {
		return false, err
	}
	if !due && waiting > 0 && len(cands) > 1 {
		return false, nil
	}
	tally := make([]dto.TallyEntry, 0, len(cands))
	for _, c := range cands {
		t := dto.TallyEntry{CandidateID: c}
		if t.Votes, err = h.repo.Election.Votes(ctx, e.ID, e.Round, c); err != nil {
			return false, err
		}
		tally = append(tally, t)
	}
	return true, rt.settle(ctx, e, cands, tally)
}

// settle ends a nomination (tally nil) or a voting round.
func (rt *Room) settle(ctx context.Context, e *model.Election, cands []string, tally []dto.TallyEntry) error {
	h := rt.hub
	online := rt.actualOnlineUsers("")
	if len(online) == 0 {
		// Nobody actually online: wait, discarding nominations and votes.
		return rt.restartElection(ctx)
	}
	switch {
	case len(cands) == 0:
		return rt.elect(ctx, e, online[rt.pick(len(online))], "random", tally)
	case len(cands) == 1:
		return rt.elect(ctx, e, cands[0], "elected", tally)
	case tally == nil: // nomination with several candidates: first vote
		return rt.startRound(ctx, e, 1, nil, online)
	}
	best, top := 0, []string{}
	for _, t := range tally {
		switch {
		case t.Votes > best:
			best, top = t.Votes, []string{t.CandidateID}
		case t.Votes == best && best > 0:
			top = append(top, t.CandidateID)
		}
	}
	switch {
	case best == 0:
		return rt.elect(ctx, e, cands[rt.pick(len(cands))], "random", tally)
	case len(top) == 1:
		return rt.elect(ctx, e, top[0], "elected", tally)
	case e.Round >= MaxElectionRounds:
		return rt.elect(ctx, e, top[rt.pick(len(top))], "random", tally)
	}
	if err := rt.startRound(ctx, e, e.Round+1, top, online); err != nil {
		return err
	}
	rt.broadcast(h.encode(EvtElectionResult, rt.id, dto.ElectionResult{ElectionID: e.ID, Round: e.Round, Outcome: "next_round", Tally: tally}))
	return nil
}

// startRound freezes the voters (actually online now) for a voting round;
// only the tied candidates advance when keep is non-nil.
func (rt *Room) startRound(ctx context.Context, e *model.Election, round int, keep, voters []string) error {
	h := rt.hub
	now := h.now()
	deadline := now.Add(VotingDuration)
	err := h.repo.Election.Transaction(ctx, func(tx *gorm.DB) error {
		if keep != nil {
			if err := h.repo.Election.KeepCandidatesWithTx(ctx, tx, e.ID, keep); err != nil {
				return err
			}
		}
		for _, v := range voters {
			if err := h.repo.Election.CreateVoterWithTx(ctx, tx, &model.ElectionVoter{Base: model.Base{ID: model.NewID(), CreatedAt: now}, ElectionID: e.ID, Round: round, UserID: v, Waiting: true}); err != nil {
				return err
			}
		}
		return h.repo.Election.StartVotingWithTx(ctx, tx, &model.Election{Base: model.Base{ID: e.ID}, Round: round, Deadline: model.NullTime(deadline)})
	})
	h.schedule(rt.id, deadline)
	return err
}

// elect hands ownership to winner. A winner in grace keeps its disconnect time,
// so the owner timeout still counts.
func (rt *Room) elect(ctx context.Context, e *model.Election, winner, outcome string, tally []dto.TallyEntry) error {
	h := rt.hub
	var offline sql.NullTime
	if !rt.actualOnline(winner) {
		if m, _ := h.repo.Member.Get(ctx, rt.id, winner); m != nil && m.OfflineSince.Valid {
			offline = m.OfflineSince
			h.schedule(rt.id, offline.Time.Add(h.cfg.OwnerOfflineTimeout))
		}
	}
	nick := ""
	if u, err := h.User(ctx, winner); err == nil {
		nick = u.Nickname
	}
	var msg dto.ChatMessage
	err := h.repo.Room.Transaction(ctx, func(tx *gorm.DB) error {
		if err := h.repo.Room.SetOwnerWithTx(ctx, tx, &model.Room{Base: model.Base{ID: rt.id}, OwnerID: winner, OwnerOfflineSince: offline}); err != nil {
			return err
		}
		if err := h.repo.Election.DeleteByRoomWithTx(ctx, tx, rt.id); err != nil {
			return err
		}
		var err error
		msg, err = rt.systemMessageTx(ctx, tx, nick+" 成为新的所有者")
		return err
	})
	if err != nil {
		return err
	}
	if tally == nil {
		tally = []dto.TallyEntry{}
	}
	rt.broadcast(h.encode(EvtElectionResult, rt.id, dto.ElectionResult{ElectionID: e.ID, Round: e.Round, Outcome: outcome, WinnerID: &winner, Tally: tally}))
	rt.broadcast(h.encode(EvtMessageCreated, rt.id, MessagePayload{Message: msg}))
	return nil
}

// systemMessageTx stores a system notice inside an existing transaction.
func (rt *Room) systemMessageTx(ctx context.Context, tx *gorm.DB, text string) (dto.ChatMessage, error) {
	m := model.Message{Base: model.Base{ID: model.NewID(), CreatedAt: rt.hub.MessageTime()}, RoomID: rt.id, Kind: model.KindSystem, Text: text}
	err := rt.hub.repo.Message.InsertWithTx(ctx, tx, &m)
	return dto.NewChatMessage(m), err
}

// Destroy, delivery, presence, access, snapshots, upload capacity.
// Callers hold rt.mu, except for cleanup.

// markDestroyingLocked persists the destroying state; from here on every
// access to the room is refused (rt.destroying also covers a failed write).
func (rt *Room) markDestroyingLocked(ctx context.Context) bool {
	h := rt.hub
	rt.destroying = true
	if err := h.repo.Room.MarkDestroying(ctx, rt.id); err != nil {
		h.log.Error("room cleanup failed", "room_id", rt.id, "stage", "mark", "err", err)
		return false
	}
	return true
}

// destroyLocked revokes access now and deletes in the background, keeping slow
// I/O out of the room lock (rt.mu held).
func (rt *Room) destroyLocked(ctx context.Context, reason string) {
	h := rt.hub
	if !rt.destroying {
		rt.markDestroyingLocked(ctx)
	}
	if rt.notified {
		return
	}
	rt.notified = true
	members, err := h.repo.Member.UserIDs(ctx, rt.id)
	if err != nil {
		members = nil
	}
	msg := h.encode(EvtRoomDestroyed, rt.id, RoomDestroyedPayload{Reason: reason})
	for u, cs := range rt.subs {
		for c := range cs {
			h.send(c, msg)
			rt.unsubscribeLocked(c)
		}
		members = append(members, u)
	}
	rt.graceUntil = map[string]time.Time{}
	rt.cancelAll()
	h.roomsChanged(members...)
	go rt.cleanup()
}

// cleanup waits for writers, then deletes files before rows: a failure leaves
// the row for the sweeper, not untracked files.
func (rt *Room) cleanup() {
	// 销毁清理需要在请求结束后继续。
	ctx := context.Background()

	h := rt.hub
	rt.mu.Lock()
	if rt.cleaning {
		rt.mu.Unlock()
		return
	}
	rt.cleaning = true
	if !rt.destroying {
		rt.destroying = true
		rt.cancelAll()
	}
	rt.mu.Unlock()
	defer func() {
		rt.mu.Lock()
		rt.cleaning = false
		rt.mu.Unlock()
	}()
	rt.writers.Wait()
	if err := h.repo.Room.MarkDestroying(ctx, rt.id); err != nil {
		h.log.Error("room cleanup failed", "room_id", rt.id, "stage", "mark", "err", err)
		return
	}
	if err := h.files.RemoveRoom(rt.id); err != nil {
		h.log.Error("room cleanup failed", "room_id", rt.id, "stage", "files", "err", err)
		return
	}
	// No foreign keys: every row belonging to the room is removed here.
	err := h.repo.Room.Transaction(ctx, func(tx *gorm.DB) error {
		for _, del := range []func(context.Context, *gorm.DB, string) error{
			h.repo.Election.DeleteByRoomWithTx, h.repo.Message.DeleteByRoomWithTx, h.repo.Attachment.DeleteByRoomWithTx,
			h.repo.Invitation.DeleteByRoomWithTx, h.repo.Ban.DeleteByRoomWithTx, h.repo.Member.DeleteByRoomWithTx, h.repo.Room.DeleteWithTx,
		} {
			if err := del(ctx, tx, rt.id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		h.log.Error("room cleanup failed", "room_id", rt.id, "stage", "rows", "err", err)
		return
	}
	h.rooms.forget(rt.id)
}

// broadcast queues msg to every subscribed connection of the room (rt.mu held).
func (rt *Room) broadcast(msg []byte) {
	for _, cs := range rt.subs {
		for c := range cs {
			rt.hub.send(c, msg)
		}
	}
}

// subscribeLocked adds c to the room (rt.mu held, membership already checked).
// Only a user's first page changes presence; further pages are free.
func (rt *Room) subscribeLocked(ctx context.Context, c *Conn) error {
	h := rt.hub
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return apperr.Err(apperr.ApiErrCodeInvalidConnection, "连接已断开")
	}
	c.rooms[rt.id] = struct{}{}
	c.mu.Unlock()
	u := c.UserID
	wasOnline := rt.actualOnline(u)
	if rt.subs[u] == nil {
		rt.subs[u] = map[*Conn]struct{}{}
	}
	rt.subs[u][c] = struct{}{}
	if wasOnline {
		return nil
	}
	delete(rt.graceUntil, u)
	if err := h.repo.Member.SetOnline(ctx, rt.id, u); err != nil {
		return err
	}
	if err := h.repo.Room.MarkOnline(ctx, rt.id, u); err != nil {
		return err
	}
	return rt.onActualOnlineLocked(ctx)
}

// unsubscribeLocked removes c from the room without presence side effects;
// used when membership itself ends (leave, kick, destroy).
func (rt *Room) unsubscribeLocked(c *Conn) {
	c.mu.Lock()
	delete(c.rooms, rt.id)
	c.mu.Unlock()
	if cs := rt.subs[c.UserID]; cs != nil {
		delete(cs, c)
		if len(cs) == 0 {
			delete(rt.subs, c.UserID)
		}
	}
	rt.dropConnBatches(c)
}

// dropConnLocked handles a page disconnecting: its upload batch ends and, if
// it was the user's last connection, the grace period starts.
func (rt *Room) dropConnLocked(ctx context.Context, c *Conn) {
	h := rt.hub
	rt.unsubscribeLocked(c)
	u := c.UserID
	if rt.actualOnline(u) || h.stopping.Load() { // on shutdown restart recovery rebuilds presence
		return
	}
	now := h.now()
	member, err := h.repo.Member.SetOffline(ctx, rt.id, u, now)
	if err != nil {
		h.log.Error("presence update failed", "room_id", rt.id, "err", err)
		return
	}
	if !member {
		return
	}
	if err := h.repo.Room.SetOwnerOffline(ctx, rt.id, u, now); err != nil {
		h.log.Error("presence update failed", "room_id", rt.id, "err", err)
	}
	rt.graceUntil[u] = now.Add(h.cfg.MemberGracePeriod)
	h.schedule(rt.id, rt.graceUntil[u])
	h.schedule(rt.id, now.Add(h.cfg.OwnerOfflineTimeout))
}

// removeMemberConnsLocked ends a user's participation on every page: used
// for leave and kick. Each page receives member.removed.
func (rt *Room) removeMemberConnsLocked(userID string, removed []byte) {
	for c := range rt.subs[userID] {
		rt.hub.send(c, removed)
		rt.unsubscribeLocked(c)
	}
	delete(rt.graceUntil, userID)
	rt.cancelUser(userID)
}

// displayOnline counts the grace period as online so a page reload does not
// make the member flicker offline for everyone else.
func (rt *Room) displayOnline(m model.MemberInfo) bool {
	h := rt.hub
	if rt.actualOnline(m.UserID) {
		return true
	}
	return m.OfflineSince.Valid && h.now().Before(m.OfflineSince.Time.Add(h.cfg.MemberGracePeriod))
}

// markEmptyIfNoneOnlineLocked starts the empty timer when nobody is shown online.
func (rt *Room) markEmptyIfNoneOnlineLocked(ctx context.Context, at time.Time) {
	h := rt.hub
	ms, err := h.repo.Member.List(ctx, rt.id)
	if err != nil {
		return
	}
	for _, m := range ms {
		if rt.displayOnline(m) {
			return
		}
	}
	if err := h.repo.Room.MarkEmpty(ctx, rt.id, at); err != nil {
		h.log.Error("empty_since update failed", "room_id", rt.id, "err", err)
		return
	}
	h.schedule(rt.id, at.Add(h.cfg.EmptyRetention))
}

// requireMember checks, under rt.mu, that the room is usable and userID is a
// member. An expired room is destroyed on access instead of being revived.
func (rt *Room) requireMember(ctx context.Context, userID string) (*model.Room, error) {
	h := rt.hub
	if rt.destroying { // cleanup may be deleting rows without the room lock
		return nil, apperr.ErrRoomDestroyed()
	}
	r, err := h.repo.Room.Get(ctx, rt.id)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, apperr.ErrRoomNotFound()
	}
	ok, err := h.repo.Member.Exists(ctx, rt.id, userID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apperr.ErrNotMember()
	}
	if err := rt.checkAlive(ctx, r); err != nil {
		return nil, err
	}
	return r, nil
}

// checkAlive rejects destroying rooms and destroys expired ones on access.
func (rt *Room) checkAlive(ctx context.Context, r *model.Room) error {
	if r.Status == model.RoomDestroying || rt.destroying {
		return apperr.ErrRoomDestroyed()
	}
	if rt.hub.Expired(r.EmptySince) {
		rt.destroyLocked(ctx, "expired")
		return apperr.ErrRoomDestroyed()
	}
	return nil
}

// requireOwner checks, at execution time, that the caller is the current
// owner with an actual connection and that no election is running.
func (rt *Room) requireOwner(ctx context.Context, userID string) (*model.Room, error) {
	r, err := rt.requireMember(ctx, userID)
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

// buildSnapshot returns the shared part of the room snapshot (rt.mu held).
func (rt *Room) buildSnapshot(ctx context.Context) (*dto.RoomSnapshot, error) {
	h := rt.hub
	r, err := h.repo.Room.Get(ctx, rt.id)
	if err != nil || r == nil || r.Status == model.RoomDestroying {
		return nil, err
	}
	ms, err := h.repo.Member.List(ctx, rt.id)
	if err != nil {
		return nil, err
	}
	snap := &dto.RoomSnapshot{
		RoomID: rt.id, Name: r.Name, Status: r.Status, OwnerID: dto.Ptr(r.OwnerID),
		OwnerOnline:    r.OwnerID != "" && rt.actualOnline(r.OwnerID),
		LastMessageSeq: r.LastMessageSeq, UsedBytes: r.UsedBytes,
		MaxFileBytes: h.cfg.MaxFileBytes, MaxRoomBytes: h.cfg.MaxRoomBytes,
		Members:          make([]dto.Member, 0, len(ms)),
		UploadingUserIDs: slices.Sorted(maps.Keys(rt.active)),
	}
	if snap.UploadingUserIDs == nil {
		snap.UploadingUserIDs = []string{}
	}
	for _, m := range ms {
		snap.Members = append(snap.Members, dto.Member{
			UserID: m.UserID, Nickname: m.Nickname,
			Online: rt.displayOnline(m), OfflineSince: dto.TimePtr(m.OfflineSince),
		})
	}
	e, err := h.repo.Election.Get(ctx, rt.id)
	if err != nil || e == nil {
		return snap, err
	}
	st := &dto.ElectionState{ID: e.ID, Phase: e.Phase, Round: e.Round, Deadline: dto.TimePtr(e.Deadline)}
	if st.CandidateIDs, err = h.repo.Election.ActiveCandidates(ctx, e.ID); err != nil {
		return nil, err
	}
	if st.EligibleVoterIDs, err = h.repo.Election.Voters(ctx, e.ID, e.Round); err != nil {
		return nil, err
	}
	if st.CompletedVoterIDs, err = h.repo.Election.CompletedVoters(ctx, e.ID, e.Round); err != nil {
		return nil, err
	}
	snap.Election = st
	return snap, nil
}

// broadcastSnapshot sends each subscribed user its own snapshot (rt.mu held).
// It runs without subscribers too: presence changes still reach room lists.
func (rt *Room) broadcastSnapshot(ctx context.Context) {
	h := rt.hub
	base, err := rt.buildSnapshot(ctx)
	if err != nil || base == nil {
		if err != nil {
			h.log.Error("snapshot failed", "room_id", rt.id, "err", err)
		}
		return
	}
	rt.notifyOnlineChange(base)
	for u, cs := range rt.subs {
		msg := h.encode(EvtRoomSnapshot, rt.id, rt.personalize(ctx, base, u))
		for c := range cs {
			h.send(c, msg)
		}
	}
}

// notifyOnlineChange sends rooms.changed to every member when the online set
// changed: room lists show the online count, even on unsubscribed pages.
func (rt *Room) notifyOnlineChange(snap *dto.RoomSnapshot) {
	online := []string{}
	for _, m := range snap.Members {
		if m.Online {
			online = append(online, m.UserID)
		}
	}
	slices.Sort(online)
	if rt.online != nil && slices.Equal(online, rt.online) {
		return
	}
	rt.online = online
	members := make([]string, 0, len(snap.Members))
	for _, m := range snap.Members {
		members = append(members, m.UserID)
	}
	rt.hub.roomsChanged(members...)
}

// reserveLocked reserves the size before streaming so concurrent uploads cannot
// overshoot the room quota (rt.mu held).
func (rt *Room) reserveLocked(r *model.Room, a *attempt) *apperr.APIError {
	h := rt.hub
	if a.size > h.cfg.MaxFileBytes {
		return apperr.ErrFileTooLarge()
	}
	if r.UsedBytes+rt.reserved+a.size > h.cfg.MaxRoomBytes {
		return apperr.Err(apperr.ApiErrCodeRoomQuotaExceeded, "会话容量已满")
	}
	rt.reserved += a.size
	a.reserved = true
	return nil
}

func (rt *Room) findBatch(ctx context.Context, userID, batchID string) (*batch, error) {
	if _, err := rt.requireMember(ctx, userID); err != nil {
		return nil, err
	}
	b := rt.batches[batchID]
	if b == nil || b.userID != userID {
		return nil, apperr.Err(apperr.ApiErrCodeUploadBatchNotFound, "上传批次不存在，请用原消息标识重新创建")
	}
	return b, nil
}

// personalize fills the recipient-only election fields on a copy.
func (rt *Room) personalize(ctx context.Context, base *dto.RoomSnapshot, userID string) dto.RoomSnapshot {
	snap := *base
	if base.Election == nil {
		return snap
	}
	e := *base.Election
	var choice string
	e.MyVoted, choice, _ = rt.hub.repo.Election.VoteOf(ctx, e.ID, e.Round, userID)
	e.MyChoice = dto.Ptr(choice)
	snap.Election = &e
	return snap
}

// roomMgr keeps one runtime per room id: its lock serialises the room.
type roomMgr struct {
	hub   *Hub
	pick  func(int) int
	mu    sync.Mutex
	rooms map[string]*Room
}

func newRoomMgr(h *Hub, pick func(int) int) *roomMgr {
	if pick == nil {
		pick = cryptoPick
	}
	return &roomMgr{hub: h, pick: pick, rooms: map[string]*Room{}}
}

func (m *roomMgr) get(id string) *Room {
	m.mu.Lock()
	defer m.mu.Unlock()
	rt := m.rooms[id]
	if rt == nil {
		rt = newRoom(m.hub, id, m.pick)
		m.rooms[id] = rt
	}
	return rt
}

// forget is called once the room's rows are gone.
func (m *roomMgr) forget(id string) {
	m.mu.Lock()
	delete(m.rooms, id)
	m.mu.Unlock()
}

// all copies, so callers lock rooms without holding mu.
func (m *roomMgr) all() []*Room {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Room, 0, len(m.rooms))
	for _, rt := range m.rooms {
		out = append(out, rt)
	}
	return out
}

func cryptoPick(n int) int {
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		panic(err)
	}
	return int(v.Int64())
}
