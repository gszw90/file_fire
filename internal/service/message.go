package service

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/model"
	"file_fire/internal/repo"
	"file_fire/internal/websocket"
)

// maxSafeInt is the largest integer exactly representable in JavaScript.
const maxSafeInt = 1<<53 - 1

type MessageService struct {
	hub      *websocket.Hub
	messages *repo.MessageRepo
}

func NewMessageService(hub *websocket.Hub, messages *repo.MessageRepo) *MessageService {
	return &MessageService{hub: hub, messages: messages}
}

// History returns one page in ascending seq order. has_older/has_newer refer
// to the whole room, not to whether the page is full.
func (s *MessageService) History(ctx context.Context, userID, roomID string, q dto.HistoryQuery) (dto.HistoryPage, error) {
	if q.Limit < 1 || q.Limit > 200 {
		return dto.HistoryPage{}, apperr.ErrInvalid("limit 需为 1-200")
	}
	if err := s.hub.WithMember(ctx, roomID, userID, nil); err != nil {
		return dto.HistoryPage{}, err
	}
	msgs := s.messages
	var page []model.Message
	var err error
	// lo/hi bound the requested window when the page is empty.
	var lo, hi int64
	switch {
	case q.Before != nil:
		page, err = msgs.Before(ctx, roomID, *q.Before, q.Limit)
		slices.Reverse(page)
		lo, hi = *q.Before, *q.Before-1
	case q.After != nil:
		page, err = msgs.After(ctx, roomID, *q.After, q.Limit)
		lo, hi = *q.After+1, *q.After
	default:
		n := *q.Around
		target, err := msgs.At(ctx, roomID, n)
		if err != nil {
			return dto.HistoryPage{}, err
		}
		if target == nil {
			return dto.HistoryPage{}, apperr.Err(apperr.ApiErrCodeNotFound, "消息不存在")
		}
		before, err := msgs.Before(ctx, roomID, n, q.Limit-1)
		if err != nil {
			return dto.HistoryPage{}, err
		}
		after, err := msgs.After(ctx, roomID, n, q.Limit-1)
		if err != nil {
			return dto.HistoryPage{}, err
		}
		nb := min(len(before), (q.Limit-1)/2)
		na := min(len(after), q.Limit-1-nb)
		nb = min(len(before), q.Limit-1-na)
		before = before[:nb]
		slices.Reverse(before)
		page = slices.Concat(before, []model.Message{*target}, after[:na])
	}
	if err != nil {
		return dto.HistoryPage{}, err
	}
	out := dto.HistoryPage{Messages: dto.NewChatMessages(page)}
	if len(page) > 0 {
		lo, hi = page[0].Seq, page[len(page)-1].Seq
	}
	if out.HasOlder, err = msgs.ExistsBefore(ctx, roomID, lo); err != nil {
		return dto.HistoryPage{}, err
	}
	if out.HasNewer, err = msgs.ExistsAfter(ctx, roomID, hi); err != nil {
		return dto.HistoryPage{}, err
	}
	return out, nil
}

// Search finds a literal substring (ASCII case-insensitive) in text messages
// and attachment names of this room only, newest first.
func (s *MessageService) Search(ctx context.Context, userID string, req dto.SearchRequest) (dto.SearchPage, error) {
	q := strings.TrimSpace(req.Q)
	if n := utf8.RuneCountInString(q); n < 1 || n > 200 {
		return dto.SearchPage{}, apperr.ErrInvalid("关键词需为 1-200 字符")
	}
	if req.Limit < 1 || req.Limit > 100 {
		return dto.SearchPage{}, apperr.ErrInvalid("limit 需为 1-100")
	}
	if err := s.hub.WithMember(ctx, req.RoomID, userID, nil); err != nil {
		return dto.SearchPage{}, err
	}
	upper := int64(maxSafeInt)
	if req.Cursor != nil {
		upper = *req.Cursor
	}
	msgs, err := s.messages.Search(ctx, req.RoomID, q, upper, req.Limit+1)
	if err != nil {
		return dto.SearchPage{}, err
	}
	page := dto.SearchPage{Hits: []dto.SearchHit{}}
	if len(msgs) > req.Limit {
		msgs = msgs[:req.Limit]
		page.NextCursor = new(strconv.FormatInt(msgs[req.Limit-1].Seq, 10))
	}
	for _, m := range msgs {
		w := dto.NewChatMessage(m)
		h := dto.SearchHit{Seq: m.Seq, MessageID: m.ID, Kind: m.Kind, Sender: w.Sender, CreatedAt: m.CreatedAt}
		if m.Attachment != nil {
			h.FileName = new(m.Attachment.OriginalName)
			h.Snippet = snippet(m.Attachment.OriginalName, q)
		} else {
			h.Snippet = snippet(m.Text, q)
		}
		page.Hits = append(page.Hits, h)
	}
	return page, nil
}

const snippetRunes = 200

// snippet returns at most 200 code points of plain text around the match.
func snippet(text, q string) string {
	if utf8.RuneCountInString(text) <= snippetRunes {
		return text
	}
	at := strings.Index(asciiLower(text), asciiLower(q))
	if at < 0 {
		at = 0
	}
	runes := []rune(text)
	matchRune := utf8.RuneCountInString(text[:at])
	start := max(0, matchRune-(snippetRunes-utf8.RuneCountInString(q))/2)
	start = min(start, len(runes)-snippetRunes)
	return string(runes[start : start+snippetRunes])
}

// asciiLower lowercases only ASCII letters, keeping byte offsets intact.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
