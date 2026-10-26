package service

import (
	"context"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/model"
	"file_fire/internal/repo"
	"file_fire/internal/storage"
	"file_fire/internal/websocket"

	"gorm.io/gorm"
)

const (
	maxBatchItems   = 100
	maxPreviewBytes = 20_000_000
)

type UploadService struct {
	hub                *websocket.Hub
	messages           *repo.MessageRepo
	files              *storage.Files
	afterPublishRename func()
}

func NewUploadService(hub *websocket.Hub, messages *repo.MessageRepo, files *storage.Files, opt websocket.Options) *UploadService {
	return &UploadService{hub: hub, messages: messages, files: files, afterPublishRename: opt.AfterPublishRename}
}

func validFileName(n string) bool {
	if !utf8.ValidString(n) || strings.TrimSpace(n) == "" {
		return false
	}
	c := utf8.RuneCountInString(n)
	return c >= 1 && c <= 255 && !strings.ContainsFunc(n, unicode.IsControl)
}

// CreateBatch takes the user+room upload lock for the caller's connection.
// Replaying the same submission on the same connection returns the original
// batch (created=false). Items already sent earlier come back succeeded.
func (s *UploadService) CreateBatch(ctx context.Context, userID, roomID string, req dto.BatchRequest) (dto.UploadBatch, bool, error) {
	if !websocket.ValidClientID(req.SubmissionID) || len(req.Items) < 1 || len(req.Items) > maxBatchItems {
		return dto.UploadBatch{}, false, apperr.ErrInvalid("批次需包含 1-100 个附件")
	}
	seen := map[string]bool{}
	for _, it := range req.Items {
		if !websocket.ValidClientID(it.ClientMessageID) || seen[it.ClientMessageID] || !validFileName(it.Name) || it.SizeBytes < 0 {
			return dto.UploadBatch{}, false, apperr.ErrInvalid("附件项无效")
		}
		seen[it.ClientMessageID] = true
	}
	return s.hub.CreateBatch(ctx, userID, roomID, req, func() ([]dto.UploadItem, error) {
		items := make([]dto.UploadItem, 0, len(req.Items))
		for _, r := range req.Items {
			it := dto.UploadItem{UploadID: model.NewID(), ClientMessageID: r.ClientMessageID, Name: r.Name, SizeBytes: r.SizeBytes, Status: dto.ItemPending}
			prev, err := s.messages.FindByClientID(ctx, roomID, userID, r.ClientMessageID)
			switch {
			case err != nil:
				return nil, err
			case prev != nil && prev.Attachment != nil && prev.Attachment.OriginalName == r.Name && prev.Attachment.SizeBytes == r.SizeBytes:
				it.Status, it.Message = dto.ItemSucceeded, new(dto.NewChatMessage(*prev))
			case prev != nil:
				it.Status, it.Error = dto.ItemFailed, apperr.ErrIdempotencyConflict()
			case r.SizeBytes > s.hub.Config().MaxFileBytes:
				it.Status, it.Error = dto.ItemFailed, apperr.ErrFileTooLarge()
			}
			items = append(items, it)
		}
		return items, nil
	})
}

// GetBatch returns the batch state, used when an item result is uncertain.
func (s *UploadService) GetBatch(ctx context.Context, userID, roomID, batchID string) (dto.UploadBatch, error) {
	return s.hub.GetBatch(ctx, userID, roomID, batchID)
}

// CompleteBatch ends the batch and releases the lock (idempotent).
func (s *UploadService) CompleteBatch(ctx context.Context, userID, roomID, batchID string) error {
	return s.hub.CompleteBatch(ctx, userID, roomID, batchID)
}

// BeginItem checks the item may stream now and reserves its declared size.
// done is set instead of up when the item already succeeded. declared is the
// Content-Length or -1. up.Ctx is done when the upload is canceled; the caller
// must then unblock the body read. ReceiveItem must follow a non-nil up.
func (s *UploadService) BeginItem(ctx context.Context, userID string, req dto.PutItemRequest, declared int64) (up *websocket.ItemUpload, done *dto.UploadItem, err error) {
	return s.hub.BeginItem(ctx, userID, req, declared)
}

// ReceiveItem streams the body of an item started by BeginItem. The body is
// written to a temp file outside the room lock, synced and renamed into place,
// and only then — after re-checking the batch, the connection and membership —
// the attachment and its message are committed.
func (s *UploadService) ReceiveItem(ctx context.Context, up *websocket.ItemUpload, body io.Reader) (dto.UploadItem, error) {
	userID, roomID := up.UserID, up.RoomID
	attID := model.NewID()
	media, previewable, ferr := s.receiveFile(roomID, attID, body, up.Size)
	if ferr == nil && s.afterPublishRename != nil {
		s.afterPublishRename()
	}
	return up.Finish(ctx, ferr, storage.AttachmentPath(roomID, attID), func() (dto.ChatMessage, bool, error) {
		me, err := s.hub.User(ctx, userID)
		if err != nil {
			return dto.ChatMessage{}, false, err
		}
		kind := model.KindFile
		if previewable {
			kind = model.KindImage
		}
		now := s.hub.MessageTime()
		att := &model.Attachment{Base: model.Base{ID: attID, CreatedAt: now}, RoomID: roomID, UploaderUserID: userID,
			OriginalName: up.Name, SizeBytes: up.Size, MediaType: media, Previewable: previewable}
		m := model.Message{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: roomID, Kind: kind,
			SenderUserID: userID, SenderNickname: me.Nickname, AttachmentID: attID,
			ClientMessageID: up.ClientMessageID, SubmissionID: up.SubmissionID, Attachment: att}
		var existing *model.Message
		err = s.messages.Transaction(ctx, func(tx *gorm.DB) error {
			var err error
			if existing, err = repo.NewMessageRepo(tx).FindByClientID(ctx, roomID, userID, up.ClientMessageID); err != nil || existing != nil {
				return err
			}
			if err := repo.NewAttachmentRepo(tx).Create(ctx, att); err != nil {
				return err
			}
			if err := s.messages.InsertTx(ctx, tx, &m); err != nil {
				return err
			}
			return repo.NewRoomRepo(tx).AddUsedBytes(ctx, roomID, up.Size)
		})
		if err != nil {
			return dto.ChatMessage{}, false, err
		}
		if existing != nil {
			return dto.NewChatMessage(*existing), true, nil
		}
		return dto.NewChatMessage(m), false, nil
	})
}

// receiveFile writes exactly size bytes to a temp file, syncs it, detects a
// safe image and renames it to its final random path.
func (s *UploadService) receiveFile(roomID, attID string, body io.Reader, size int64) (media string, previewable bool, apiErr *apperr.APIError) {
	f, tmp, err := s.files.CreateTemp(roomID)
	if err != nil {
		return "", false, apperr.File(err)
	}
	w := &errWriter{w: f}
	n, err := io.Copy(w, io.LimitReader(body, size+1))
	if err == nil && n != size {
		err = apperr.ErrInvalid("文件大小与声明不符")
	}
	if err == nil {
		err = storage.SyncAndClose(f)
		if err != nil {
			w.err = err
		}
	} else {
		f.Close()
	}
	if err == nil {
		media, previewable, err = s.detectImage(tmp, size)
	}
	if err == nil {
		err = s.files.Publish(tmp, roomID, attID)
		w.err = err
	}
	if err != nil {
		s.files.Remove(tmp)
		if e, ok := errors.AsType[*apperr.APIError](err); ok {
			return "", false, e
		}
		if w.err != nil {
			return "", false, apperr.File(err)
		}
		return "", false, apperr.Err(apperr.ApiErrCodeInternal, "上传中断，请重试")
	}
	return media, previewable, nil
}

// errWriter remembers write-side errors so they are not mistaken for an
// interrupted request body.
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) Write(p []byte) (int, error) {
	n, err := e.w.Write(p)
	if err != nil {
		e.err = err
	}
	return n, err
}

// detectImage reads only the image header: JPEG/PNG/GIF up to 20 MB are
// previewable; nothing else is ever served inline.
func (s *UploadService) detectImage(name string, size int64) (string, bool, error) {
	f, err := s.files.Rooms.Open(name)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	_, format, err := image.DecodeConfig(f)
	if err != nil {
		return "application/octet-stream", false, nil
	}
	switch format {
	case "jpeg", "png", "gif":
		return "image/" + format, size <= maxPreviewBytes, nil
	}
	return "application/octet-stream", false, nil
}
