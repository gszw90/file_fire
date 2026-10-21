package websocket

import (
	"context"
	"time"

	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/model"
)

// batch is one user's attachment submission in a room. At most one batch per
// user and room is active; it is bound to the page connection that created it.
type batch struct {
	id, userID, submissionID string
	conn                     *Conn
	items                    []*item
	active                   bool
	finishedAt               time.Time
}

type item struct {
	dto.UploadItem
	started bool     // a stream was attempted; earlier failed items can no longer be retried in this batch
	att     *attempt // running stream, nil when idle
}

// attempt is one running stream. Only the attempt that reserved capacity may
// release it, so a stale stream can never free a newer batch's resources.
type attempt struct {
	size     int64
	reserved bool
	canceled bool
	cause    *apperr.APIError
	cancel   context.CancelFunc // signals the handler to stop the body read
}

func (a *attempt) release(rt *Room) {
	if a.reserved {
		rt.reserved -= a.size
		a.reserved = false
	}
}

func (a *attempt) abort(rt *Room, cause *apperr.APIError) {
	if a.canceled {
		return
	}
	a.canceled, a.cause = true, cause
	a.release(rt)
	a.cancel()
}

func (b *batch) wire() dto.UploadBatch {
	out := dto.UploadBatch{BatchID: b.id, SubmissionID: b.submissionID, ConnectionID: b.conn.ID, Items: make([]dto.UploadItem, len(b.items))}
	for i, it := range b.items {
		out.Items[i] = it.UploadItem
	}
	return out
}

// cancel ends the batch: running streams abort and the user's upload lock is
// released. Succeeded items stay; pending items simply never run.
func (b *batch) cancel(rt *Room, cause *apperr.APIError) {
	if !b.active {
		return
	}
	b.active = false
	b.finishedAt = time.Now()
	if rt.active[b.userID] == b {
		delete(rt.active, b.userID)
	}
	for _, it := range b.items {
		if it.att != nil {
			it.att.abort(rt, cause)
			it.att = nil
			it.Status, it.Error = dto.ItemFailed, cause
		}
	}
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

// reserveLocked reserves an item's declared size before its stream starts
// (rt.mu held). used + reserved + size must stay within the room limit;
// equal is allowed. A lowered limit only blocks new uploads.
func (h *Hub) reserveLocked(rt *Room, r *model.Room, a *attempt) *apperr.APIError {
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

// CreateBatch takes the user+room upload lock for the caller's connection.
// Replaying the same submission on the same connection returns the original
// batch (created=false). prepare builds the items under the room lock, so
// their earlier results cannot change meanwhile.
func (h *Hub) CreateBatch(userID, roomID, connID, submissionID string, prepare func() ([]dto.UploadItem, error)) (dto.UploadBatch, bool, error) {
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, err := h.requireMember(rt, userID); err != nil {
		return dto.UploadBatch{}, false, err
	}
	conn := h.connByID(connID)
	if conn == nil || conn.UserID != userID {
		return dto.UploadBatch{}, false, apperr.Err(apperr.ApiErrCodeInvalidConnection, "连接无效")
	}
	if !conn.subscribed(roomID) {
		return dto.UploadBatch{}, false, apperr.Err(apperr.ApiErrCodeInvalidConnection, "连接未进入该会话")
	}
	for _, b := range rt.batches {
		if b.conn == conn && b.submissionID == submissionID {
			return b.wire(), false, nil
		}
	}
	if rt.active[userID] != nil {
		return dto.UploadBatch{}, false, apperr.Err(apperr.ApiErrCodeUploadBusy, "本身份正在该会话发送附件")
	}
	items, err := prepare()
	if err != nil {
		return dto.UploadBatch{}, false, err
	}
	b := &batch{id: model.NewID(), userID: userID, submissionID: submissionID, conn: conn, active: true}
	for _, it := range items {
		b.items = append(b.items, &item{UploadItem: it})
	}
	rt.batches[b.id] = b
	rt.active[userID] = b
	h.broadcastSnapshot(rt)
	return b.wire(), true, nil
}

func (h *Hub) findBatch(rt *Room, userID, batchID string) (*batch, error) {
	if _, err := h.requireMember(rt, userID); err != nil {
		return nil, err
	}
	b := rt.batches[batchID]
	if b == nil || b.userID != userID {
		return nil, apperr.Err(apperr.ApiErrCodeUploadBatchNotFound, "上传批次不存在，请用原消息标识重新创建")
	}
	return b, nil
}

// GetBatch returns the batch state, used when an item result is uncertain.
func (h *Hub) GetBatch(userID, roomID, batchID string) (dto.UploadBatch, error) {
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	b, err := h.findBatch(rt, userID, batchID)
	if err != nil {
		return dto.UploadBatch{}, err
	}
	return b.wire(), nil
}

// CompleteBatch ends the batch and releases the lock (idempotent).
func (h *Hub) CompleteBatch(userID, roomID, batchID string) error {
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	b, err := h.findBatch(rt, userID, batchID)
	if err != nil {
		return err
	}
	if b.active {
		b.cancel(rt, apperr.ErrInvalid("批次已结束"))
		h.broadcastSnapshot(rt)
	}
	return nil
}

// ItemUpload is one item stream started by BeginItem; Finish must be called.
type ItemUpload struct {
	h  *Hub
	rt *Room
	b  *batch
	it *item
	a  *attempt

	// Ctx is done when the upload is canceled (leave, kick, destroy, batch
	// cancel); the caller must then stop reading the body.
	Ctx context.Context

	UserID, RoomID                      string
	Name, ClientMessageID, SubmissionID string
	Size                                int64
}

// BeginItem checks that the item may stream now (order, connection,
// capacity) and reserves its declared size. done is set instead of u when the
// item already succeeded. declared is the Content-Length or -1.
func (h *Hub) BeginItem(userID, roomID, batchID, uploadID string, declared int64) (u *ItemUpload, done *dto.UploadItem, err error) {
	rt := h.room(roomID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	b, err := h.findBatch(rt, userID, batchID)
	if err != nil {
		return nil, nil, err
	}
	idx := -1
	for i, it := range b.items {
		if it.UploadID == uploadID {
			idx = i
		}
	}
	if idx < 0 {
		return nil, nil, apperr.Err(apperr.ApiErrCodeUploadBatchNotFound, "上传项不存在")
	}
	it := b.items[idx]
	if it.Status == dto.ItemSucceeded {
		return nil, new(it.UploadItem), nil
	}
	if !b.active {
		return nil, nil, apperr.Err(apperr.ApiErrCodeUploadBatchNotFound, "上传批次已结束")
	}
	if it.Status == dto.ItemUploading {
		return nil, nil, apperr.Err(apperr.ApiErrCodeUploadItemBusy, "该附件正在上传")
	}
	for j, other := range b.items {
		if (j < idx && (other.Status == dto.ItemPending || other.Status == dto.ItemUploading)) || (j > idx && other.started) {
			return nil, nil, apperr.Err(apperr.ApiErrCodeUploadOutOfOrder, "请按顺序上传")
		}
	}
	if !b.conn.subscribed(roomID) {
		return nil, nil, apperr.Err(apperr.ApiErrCodeInvalidConnection, "上传页面已断开")
	}
	r, err := h.repo.Room.Get(roomID)
	if err != nil || r == nil {
		return nil, nil, apperr.Err(apperr.ApiErrCodeStorageUnavailable, "存储暂时不可用")
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &attempt{size: it.SizeBytes, cancel: cancel}
	fail := func(e *apperr.APIError) (*ItemUpload, *dto.UploadItem, error) {
		cancel()
		it.started = true
		it.Status, it.Error, it.Message = dto.ItemFailed, e, nil
		return nil, nil, e
	}
	if declared >= 0 && declared != it.SizeBytes {
		return fail(apperr.ErrInvalid("文件大小与声明不符"))
	}
	if e := h.reserveLocked(rt, r, a); e != nil {
		return fail(e)
	}
	it.started, it.att = true, a
	it.Status, it.Error = dto.ItemUploading, nil
	rt.writers.Add(1)
	return &ItemUpload{h: h, rt: rt, b: b, it: it, a: a, UserID: userID, RoomID: roomID, Ctx: ctx,
		Name: it.Name, ClientMessageID: it.ClientMessageID, SubmissionID: b.submissionID, Size: it.SizeBytes}, nil, nil
}

// Finish ends the stream. ferr is the receive failure; otherwise the file is
// in place at path and, unless the upload was canceled or the user left
// meanwhile, commit stores it (room lock held). commit reports an existing
// message when an earlier attempt already published this item. A file that
// does not end up referenced is discarded.
func (u *ItemUpload) Finish(ferr *apperr.APIError, path string, commit func() (msg dto.ChatMessage, existing bool, err error)) (dto.UploadItem, error) {
	h, rt, it, a := u.h, u.rt, u.it, u.a
	defer rt.writers.Done()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	finish := func(e *apperr.APIError) (dto.UploadItem, error) {
		a.release(rt)
		if a.canceled && a.cause != nil {
			e = a.cause
		}
		if it.att == a {
			it.att = nil
			it.Status, it.Error = dto.ItemFailed, e
		}
		return it.UploadItem, e
	}
	if ferr != nil {
		return finish(ferr)
	}
	b := u.b
	if it.att != a || a.canceled || !b.active || rt.batches[b.id] != b || !b.conn.subscribed(rt.id) {
		h.Discard(path)
		return finish(apperr.Err(apperr.ApiErrCodeInvalidConnection, "上传已取消"))
	}
	if _, err := h.requireMember(rt, u.UserID); err != nil {
		h.Discard(path)
		return finish(apperr.AsAPIError(err))
	}
	msg, existing, err := commit()
	if err != nil {
		h.Discard(path)
		return finish(apperr.AsAPIError(err))
	}
	a.release(rt)
	it.att = nil
	it.Status, it.Error, it.Message = dto.ItemSucceeded, nil, &msg
	if existing { // published by an earlier attempt; never twice
		h.Discard(path)
		return it.UploadItem, nil
	}
	h.broadcast(rt, event(EvtMessageCreated, rt.id, "", MessagePayload{Message: msg}))
	h.broadcastSnapshot(rt)
	return it.UploadItem, nil
}

// Discard removes a file that ended up unreferenced; a failed removal is
// retried by the sweeper.
func (h *Hub) Discard(path string) {
	if err := h.files.Remove(path); err != nil {
		h.addPendingDelete(path)
	}
}
