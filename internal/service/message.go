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
func (s *MessageService) History(ctx context.Context, userID, roomID string, query dto.HistoryQuery) (dto.HistoryPage, error) {
	if query.Limit < 1 || query.Limit > 200 {
		return dto.HistoryPage{}, apperr.ErrInvalid("limit 需为 1-200")
	}
	if err := s.hub.WithMember(ctx, roomID, userID, nil); err != nil {
		return dto.HistoryPage{}, err
	}
	messages := s.messages
	var page []model.Message
	var err error
	// 空页时仍保留请求窗口的序号边界。
	var firstSeq, lastSeq int64
	switch {
	case query.Before != nil:
		page, err = messages.Before(ctx, roomID, *query.Before, query.Limit)
		slices.Reverse(page)
		firstSeq, lastSeq = *query.Before, *query.Before-1
	case query.After != nil:
		page, err = messages.After(ctx, roomID, *query.After, query.Limit)
		firstSeq, lastSeq = *query.After+1, *query.After
	default:
		aroundSeq := *query.Around
		target, err := messages.At(ctx, roomID, aroundSeq)
		if err != nil {
			return dto.HistoryPage{}, err
		}
		if target == nil {
			return dto.HistoryPage{}, apperr.Err(apperr.ApiErrCodeNotFound, "消息不存在")
		}
		before, err := messages.Before(ctx, roomID, aroundSeq, query.Limit-1)
		if err != nil {
			return dto.HistoryPage{}, err
		}
		after, err := messages.After(ctx, roomID, aroundSeq, query.Limit-1)
		if err != nil {
			return dto.HistoryPage{}, err
		}
		beforeCount := min(len(before), (query.Limit-1)/2)
		afterCount := min(len(after), query.Limit-1-beforeCount)
		beforeCount = min(len(before), query.Limit-1-afterCount)
		before = before[:beforeCount]
		slices.Reverse(before)
		page = slices.Concat(before, []model.Message{*target}, after[:afterCount])
	}
	if err != nil {
		return dto.HistoryPage{}, err
	}
	out := dto.HistoryPage{Messages: dto.NewChatMessages(page)}
	if len(page) > 0 {
		firstSeq, lastSeq = page[0].Seq, page[len(page)-1].Seq
	}
	if out.HasOlder, err = messages.ExistsBefore(ctx, roomID, firstSeq); err != nil {
		return dto.HistoryPage{}, err
	}
	if out.HasNewer, err = messages.ExistsAfter(ctx, roomID, lastSeq); err != nil {
		return dto.HistoryPage{}, err
	}
	return out, nil
}

// Search finds a literal substring (ASCII case-insensitive) in text messages
// and attachment names of this room only, newest first.
func (s *MessageService) Search(ctx context.Context, userID string, req dto.SearchRequest) (dto.SearchPage, error) {
	searchText := strings.TrimSpace(req.Q)
	if runeCount := utf8.RuneCountInString(searchText); runeCount < 1 || runeCount > 200 {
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
	messages, err := s.messages.Search(ctx, req.RoomID, searchText, upper, req.Limit+1)
	if err != nil {
		return dto.SearchPage{}, err
	}
	page := dto.SearchPage{Hits: []dto.SearchHit{}}
	if len(messages) > req.Limit {
		messages = messages[:req.Limit]
		page.NextCursor = new(strconv.FormatInt(messages[req.Limit-1].Seq, 10))
	}
	for _, message := range messages {
		chatMessage := dto.NewChatMessage(message)
		hit := dto.SearchHit{Seq: message.Seq, MessageID: message.ID, Kind: message.Kind, Sender: chatMessage.Sender, CreatedAt: message.CreatedAt}
		if message.Attachment != nil {
			hit.FileName = new(message.Attachment.OriginalName)
			hit.Snippet = snippet(message.Attachment.OriginalName, searchText)
		} else {
			hit.Snippet = snippet(message.Text, searchText)
		}
		page.Hits = append(page.Hits, hit)
	}
	return page, nil
}

const snippetRunes = 200

// snippet returns at most 200 code points of plain text around the match.
func snippet(text, searchText string) string {
	if utf8.RuneCountInString(text) <= snippetRunes {
		return text
	}
	at := strings.Index(asciiLower(text), asciiLower(searchText))
	if at < 0 {
		at = 0
	}
	runes := []rune(text)
	matchRune := utf8.RuneCountInString(text[:at])
	start := max(0, matchRune-(snippetRunes-utf8.RuneCountInString(searchText))/2)
	start = min(start, len(runes)-snippetRunes)
	return string(runes[start : start+snippetRunes])
}

// asciiLower lowercases only ASCII letters, keeping byte offsets intact.
func asciiLower(text string) string {
	b := []byte(text)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
