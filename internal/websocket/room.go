package websocket

import (
	"context"
	"database/sql"
	"slices"
	"sync"
	"time"

	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/model"
	"file_fire/internal/repo"
)

// Room is the in-memory runtime of one room. All fields are guarded by mu,
// which also serialises every state change of the room (SQL included).
type Room struct {
	id  string
	hub *Hub // deps for election logic
	mu  sync.Mutex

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

func newRoom(h *Hub, id string) *Room {
	return &Room{
		id:         id,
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
func (rt *Room) newElectionTx(tx *repo.Repos, now time.Time, exclude string) error {
	if err := tx.Election.DeleteByRoom(rt.id); err != nil {
		return err
	}
	e := model.Election{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: rt.id, Phase: model.PhaseWaiting}
	if len(rt.actualOnlineUsers(exclude)) > 0 {
		deadline := now.Add(NominationDuration)
		e.Phase, e.Deadline = model.PhaseNomination, model.NullTime(deadline)
		rt.hub.schedule(rt.id, deadline)
	}
	return tx.Election.Create(&e)
}

// startElectionTx revokes the owner and starts succession. exclude is a user
// whose connections are about to be removed (the leaving owner).
func (rt *Room) startElectionTx(tx *repo.Repos, now time.Time, exclude string) error {
	if err := tx.Room.RevokeOwner(rt.id); err != nil {
		return err
	}
	return rt.newElectionTx(tx, now, exclude)
}

func (rt *Room) restartElection() error {
	h := rt.hub
	return h.InTx(func(tx *repo.Repos) error { return rt.newElectionTx(tx, h.now(), "") })
}

// onActualOnlineLocked: someone came online; a waiting election restarts
// with a new id and a fresh one-minute nomination.
func (rt *Room) onActualOnlineLocked() error {
	e, err := rt.hub.repo.Election.Get(rt.id)
	if err != nil || e == nil || e.Phase != model.PhaseWaiting {
		return err
	}
	return rt.restartElection()
}

// open reports whether the phase deadline has not passed yet.
func (rt *Room) open(e *model.Election) bool {
	return e.Deadline.Valid && rt.hub.now().Before(e.Deadline.Time)
}

// advanceElectionLocked settles every election step that is due (rt.mu held).
// It is idempotent: stale timer callbacks find nothing to do.
func (rt *Room) advanceElectionLocked() (changed bool) {
	for range 8 {
		step, err := rt.electionStepLocked()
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

func (rt *Room) electionStepLocked() (bool, error) {
	h := rt.hub
	e, err := h.repo.Election.Get(rt.id)
	if err != nil || e == nil || e.Phase == model.PhaseWaiting {
		return false, err
	}
	if len(rt.actualOnlineUsers("")) == 0 {
		return true, rt.restartElection()
	}
	due := e.Deadline.Valid && !rt.open(e)
	cands, err := h.repo.Election.ActiveCandidates(e.ID)
	if err != nil {
		return false, err
	}
	if e.Phase == model.PhaseNomination {
		if !due {
			return false, nil
		}
		return true, rt.settle(e, cands, nil)
	}
	waiting, err := h.repo.Election.WaitingVoters(e.ID, e.Round)
	if err != nil {
		return false, err
	}
	if !due && waiting > 0 && len(cands) > 1 {
		return false, nil
	}
	tally := make([]dto.TallyEntry, 0, len(cands))
	for _, c := range cands {
		t := dto.TallyEntry{CandidateID: c}
		if t.Votes, err = h.repo.Election.Votes(e.ID, e.Round, c); err != nil {
			return false, err
		}
		tally = append(tally, t)
	}
	return true, rt.settle(e, cands, tally)
}

// settle ends a nomination (tally nil) or a voting round.
func (rt *Room) settle(e *model.Election, cands []string, tally []dto.TallyEntry) error {
	h := rt.hub
	now := h.now()
	online := rt.actualOnlineUsers("")
	if len(online) == 0 {
		// Nobody actually online: wait, discarding nominations and votes.
		return rt.restartElection()
	}
	switch {
	case len(cands) == 0:
		return rt.elect(e, online[h.pick(len(online))], "random", tally)
	case len(cands) == 1:
		return rt.elect(e, cands[0], "elected", tally)
	case tally == nil: // nomination with several candidates: first vote
		return rt.startRound(e, 1, nil, online, now)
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
		return rt.elect(e, cands[h.pick(len(cands))], "random", tally)
	case len(top) == 1:
		return rt.elect(e, top[0], "elected", tally)
	case e.Round >= MaxElectionRounds:
		return rt.elect(e, top[h.pick(len(top))], "random", tally)
	}
	if err := rt.startRound(e, e.Round+1, top, online, now); err != nil {
		return err
	}
	rt.broadcast(h.encode(EvtElectionResult, rt.id, dto.ElectionResult{ElectionID: e.ID, Round: e.Round, Outcome: "next_round", Tally: tally}))
	return nil
}

// startRound freezes the voters (actually online now) for a voting round;
// only the tied candidates advance when keep is non-nil.
func (rt *Room) startRound(e *model.Election, round int, keep, voters []string, now time.Time) error {
	h := rt.hub
	deadline := now.Add(VotingDuration)
	err := h.InTx(func(tx *repo.Repos) error {
		if keep != nil {
			if err := tx.Election.KeepCandidates(e.ID, keep); err != nil {
				return err
			}
		}
		for _, v := range voters {
			if err := tx.Election.CreateVoter(e.ID, round, v, now); err != nil {
				return err
			}
		}
		return tx.Election.StartVoting(e.ID, round, deadline)
	})
	h.schedule(rt.id, deadline)
	return err
}

// elect hands ownership to winner. A winner in grace keeps its disconnect time,
// so the owner timeout still counts.
func (rt *Room) elect(e *model.Election, winner, outcome string, tally []dto.TallyEntry) error {
	h := rt.hub
	var offline sql.NullTime
	if !rt.actualOnline(winner) {
		if m, _ := h.repo.Member.Get(rt.id, winner); m != nil && m.OfflineSince.Valid {
			offline = m.OfflineSince
			h.schedule(rt.id, offline.Time.Add(h.cfg.OwnerOfflineTimeout))
		}
	}
	nick := ""
	if u, err := h.User(winner); err == nil {
		nick = u.Nickname
	}
	var msg dto.ChatMessage
	err := h.InTx(func(tx *repo.Repos) error {
		if err := tx.Room.SetOwner(rt.id, winner, offline); err != nil {
			return err
		}
		if err := tx.Election.DeleteByRoom(rt.id); err != nil {
			return err
		}
		var err error
		msg, err = rt.systemMessageTx(tx, nick+" 成为新的所有者")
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
func (rt *Room) systemMessageTx(tx *repo.Repos, text string) (dto.ChatMessage, error) {
	m := model.Message{Base: model.Base{ID: model.NewID(), CreatedAt: rt.hub.MessageTime()}, RoomID: rt.id, Kind: model.KindSystem, Text: text}
	err := tx.Message.Insert(&m)
	return dto.NewChatMessage(m), err
}

// Destroy, delivery, presence, access, snapshots, upload capacity.
// Callers hold rt.mu, except for cleanup.

// markDestroyingLocked persists the destroying state; from here on every
// access to the room is refused (rt.destroying also covers a failed write).
func (rt *Room) markDestroyingLocked() bool {
	h := rt.hub
	rt.destroying = true
	if err := h.repo.Room.MarkDestroying(rt.id); err != nil {
		h.log.Error("room cleanup failed", "room_id", rt.id, "stage", "mark", "err", err)
		return false
	}
	return true
}

// destroyLocked revokes access now and deletes in the background, keeping slow
// I/O out of the room lock (rt.mu held).
func (rt *Room) destroyLocked(reason string) {
	h := rt.hub
	if !rt.destroying {
		rt.markDestroyingLocked()
	}
	if rt.notified {
		return
	}
	rt.notified = true
	members, err := h.repo.Member.UserIDs(rt.id)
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
	if err := h.repo.Room.MarkDestroying(rt.id); err != nil {
		h.log.Error("room cleanup failed", "room_id", rt.id, "stage", "mark", "err", err)
		return
	}
	if err := h.files.RemoveRoom(rt.id); err != nil {
		h.log.Error("room cleanup failed", "room_id", rt.id, "stage", "files", "err", err)
		return
	}
	// No foreign keys: every row belonging to the room is removed here.
	err := h.InTx(func(tx *repo.Repos) error {
		for _, del := range []func(string) error{
			tx.Election.DeleteByRoom, tx.Message.DeleteByRoom, tx.Attachment.DeleteByRoom,
			tx.Invitation.DeleteByRoom, tx.Ban.DeleteByRoom, tx.Member.DeleteByRoom, tx.Room.Delete,
		} {
			if err := del(rt.id); err != nil {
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
func (rt *Room) subscribeLocked(c *Conn) error {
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
	if err := h.repo.Member.SetOnline(rt.id, u); err != nil {
		return err
	}
	if err := h.repo.Room.MarkOnline(rt.id, u); err != nil {
		return err
	}
	return rt.onActualOnlineLocked()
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
func (rt *Room) dropConnLocked(c *Conn) {
	h := rt.hub
	rt.unsubscribeLocked(c)
	u := c.UserID
	if rt.actualOnline(u) || h.stopping.Load() { // on shutdown restart recovery rebuilds presence
		return
	}
	now := h.now()
	member, err := h.repo.Member.SetOffline(rt.id, u, now)
	if err != nil {
		h.log.Error("presence update failed", "room_id", rt.id, "err", err)
		return
	}
	if !member {
		return
	}
	if err := h.repo.Room.SetOwnerOffline(rt.id, u, now); err != nil {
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
func (rt *Room) markEmptyIfNoneOnlineLocked(at time.Time) {
	h := rt.hub
	ms, err := h.repo.Member.List(rt.id)
	if err != nil {
		return
	}
	for _, m := range ms {
		if rt.displayOnline(m) {
			return
		}
	}
	if err := h.repo.Room.MarkEmpty(rt.id, at); err != nil {
		h.log.Error("empty_since update failed", "room_id", rt.id, "err", err)
		return
	}
	h.schedule(rt.id, at.Add(h.cfg.EmptyRetention))
}

// requireMember checks, under rt.mu, that the room is usable and userID is a
// member. An expired room is destroyed on access instead of being revived.
func (rt *Room) requireMember(userID string) (*model.Room, error) {
	h := rt.hub
	if rt.destroying { // cleanup may be deleting rows without the room lock
		return nil, apperr.ErrRoomDestroyed()
	}
	r, err := h.repo.Room.Get(rt.id)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, apperr.ErrRoomNotFound()
	}
	ok, err := h.repo.Member.Exists(rt.id, userID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apperr.ErrNotMember()
	}
	if err := rt.checkAlive(r); err != nil {
		return nil, err
	}
	return r, nil
}

// checkAlive rejects destroying rooms and destroys expired ones on access.
func (rt *Room) checkAlive(r *model.Room) error {
	if r.Status == model.RoomDestroying || rt.destroying {
		return apperr.ErrRoomDestroyed()
	}
	if rt.hub.Expired(r.EmptySince) {
		rt.destroyLocked("expired")
		return apperr.ErrRoomDestroyed()
	}
	return nil
}

// requireOwner checks, at execution time, that the caller is the current
// owner with an actual connection and that no election is running.
func (rt *Room) requireOwner(userID string) (*model.Room, error) {
	r, err := rt.requireMember(userID)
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
func (rt *Room) buildSnapshot() (*dto.RoomSnapshot, error) {
	h := rt.hub
	r, err := h.repo.Room.Get(rt.id)
	if err != nil || r == nil || r.Status == model.RoomDestroying {
		return nil, err
	}
	ms, err := h.repo.Member.List(rt.id)
	if err != nil {
		return nil, err
	}
	snap := &dto.RoomSnapshot{
		RoomID: rt.id, Name: r.Name, Status: r.Status, OwnerID: dto.Ptr(r.OwnerID),
		OwnerOnline:    r.OwnerID != "" && rt.actualOnline(r.OwnerID),
		LastMessageSeq: r.LastMessageSeq, UsedBytes: r.UsedBytes,
		MaxFileBytes: h.cfg.MaxFileBytes, MaxRoomBytes: h.cfg.MaxRoomBytes,
		Members: make([]dto.Member, 0, len(ms)),
		UploadingUserIDs: slices.Sorted(func(yield func(string) bool) {
			for u := range rt.active {
				if !yield(u) {
					return
				}
			}
		}),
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
	e, err := h.repo.Election.Get(rt.id)
	if err != nil || e == nil {
		return snap, err
	}
	st := &dto.ElectionState{ID: e.ID, Phase: e.Phase, Round: e.Round, Deadline: dto.TimePtr(e.Deadline)}
	if st.CandidateIDs, err = h.repo.Election.ActiveCandidates(e.ID); err != nil {
		return nil, err
	}
	if st.EligibleVoterIDs, err = h.repo.Election.Voters(e.ID, e.Round); err != nil {
		return nil, err
	}
	if st.CompletedVoterIDs, err = h.repo.Election.CompletedVoters(e.ID, e.Round); err != nil {
		return nil, err
	}
	snap.Election = st
	return snap, nil
}

// broadcastSnapshot sends each subscribed user its own snapshot (rt.mu held).
// It runs without subscribers too: presence changes still reach room lists.
func (rt *Room) broadcastSnapshot() {
	h := rt.hub
	base, err := rt.buildSnapshot()
	if err != nil || base == nil {
		if err != nil {
			h.log.Error("snapshot failed", "room_id", rt.id, "err", err)
		}
		return
	}
	rt.notifyOnlineChange(base)
	for u, cs := range rt.subs {
		msg := h.encode(EvtRoomSnapshot, rt.id, rt.personalize(base, u))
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

func (rt *Room) findBatch(userID, batchID string) (*batch, error) {
	if _, err := rt.requireMember(userID); err != nil {
		return nil, err
	}
	b := rt.batches[batchID]
	if b == nil || b.userID != userID {
		return nil, apperr.Err(apperr.ApiErrCodeUploadBatchNotFound, "上传批次不存在，请用原消息标识重新创建")
	}
	return b, nil
}

// personalize fills the recipient-only election fields on a copy.
func (rt *Room) personalize(base *dto.RoomSnapshot, userID string) dto.RoomSnapshot {
	snap := *base
	if base.Election == nil {
		return snap
	}
	e := *base.Election
	var choice string
	e.MyVoted, choice, _ = rt.hub.repo.Election.VoteOf(e.ID, e.Round, userID)
	e.MyChoice = dto.Ptr(choice)
	snap.Election = &e
	return snap
}

// roomMgr keeps one runtime per room id: its lock serialises the room.
type roomMgr struct {
	hub   *Hub
	mu    sync.Mutex
	rooms map[string]*Room
}

func newRoomMgr(h *Hub) *roomMgr { return &roomMgr{hub: h, rooms: map[string]*Room{}} }

func (m *roomMgr) get(id string) *Room {
	m.mu.Lock()
	defer m.mu.Unlock()
	rt := m.rooms[id]
	if rt == nil {
		rt = newRoom(m.hub, id)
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
