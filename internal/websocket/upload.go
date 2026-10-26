package websocket

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/storage"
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

// Finish ends the stream (ferr: receive failure). Membership and cancellation
// are rechecked under the room lock: the body was read without it. commit
// reports existing if an earlier attempt already published the item.
func (u *ItemUpload) Finish(ctx context.Context, ferr *apperr.APIError, path string, commit func() (msg dto.ChatMessage, existing bool, err error)) (dto.UploadItem, error) {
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
	if _, err := rt.requireMember(ctx, u.UserID); err != nil {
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
	rt.broadcast(h.encode(EvtMessageCreated, rt.id, MessagePayload{Message: msg}))
	rt.broadcastSnapshot(ctx)
	return it.UploadItem, nil
}

const finishedBatchTTL = 10 * time.Minute

// fileJanitor deletes unreferenced upload files and retries failures by exact
// path: a directory scan is unsafe while uploads run.
type fileJanitor struct {
	files *storage.Files
	log   *slog.Logger

	mu      sync.Mutex
	pending map[string]struct{}
}

func newFileJanitor(files *storage.Files, log *slog.Logger) *fileJanitor {
	return &fileJanitor{files: files, log: log, pending: map[string]struct{}{}}
}

func (j *fileJanitor) discard(path string) {
	if err := j.files.Remove(path); err != nil {
		j.mu.Lock()
		j.pending[path] = struct{}{}
		j.mu.Unlock()
	}
}

func (j *fileJanitor) retry() {
	j.mu.Lock()
	paths := make([]string, 0, len(j.pending))
	for p := range j.pending {
		paths = append(paths, p)
	}
	j.mu.Unlock()
	for _, p := range paths {
		if err := j.files.Remove(p); err != nil {
			j.log.Error("failed publish cleanup", "path", p, "err", err)
			continue
		}
		j.mu.Lock()
		delete(j.pending, p)
		j.mu.Unlock()
	}
}
