package websocket

// command.go validates payloads before any lock is taken, then dispatches
// room commands to Room and connection/user commands to Hub.

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	apperr "file_fire/internal/errors"
)

const maxTextRunes = 10_000

// Cmd identifies the connection and request a command came from.
type Cmd struct {
	Conn      *Conn
	RequestID string
}

// commands maps each client command to its handler. payload user_id fields
// only name targets: trusting them as the operator would allow impersonation.
var commands = map[string]struct {
	needsRoom bool
	run       func(ctx context.Context, h *Hub, cmd Cmd, room string, p json.RawMessage) error
}{
	CmdRoomCreate: {false, func(ctx context.Context, h *Hub, cmd Cmd, _ string, _ json.RawMessage) error {
		return h.createRoom(ctx, cmd)
	}},
	CmdRoomJoin: {true, func(ctx context.Context, h *Hub, cmd Cmd, room string, p json.RawMessage) error {
		var v JoinPayload
		if err := decode(p, &v); err != nil || v.InviteSecret == "" {
			return invalid()
		}
		return h.rooms.get(room).join(ctx, cmd, v.InviteSecret, v.DeviceID)
	}},
	CmdRoomResume: {true, func(ctx context.Context, h *Hub, cmd Cmd, room string, _ json.RawMessage) error {
		return h.rooms.get(room).resume(ctx, cmd)
	}},
	CmdRoomLeave: {true, func(ctx context.Context, h *Hub, cmd Cmd, room string, _ json.RawMessage) error {
		return h.rooms.get(room).leave(ctx, cmd)
	}},
	CmdMessageSend: {true, func(ctx context.Context, h *Hub, cmd Cmd, room string, p json.RawMessage) error {
		var v SendTextPayload
		if err := decode(p, &v); err != nil {
			return invalid()
		}
		return h.rooms.get(room).sendText(ctx, cmd, v.ClientMessageID, v.SubmissionID, v.Text)
	}},
	CmdUserRename: {false, func(ctx context.Context, h *Hub, cmd Cmd, _ string, p json.RawMessage) error {
		var v RenamePayload
		if err := decode(p, &v); err != nil {
			return invalid()
		}
		return h.rename(ctx, cmd, v.Nickname)
	}},
	CmdRoomRename: {true, func(ctx context.Context, h *Hub, cmd Cmd, room string, p json.RawMessage) error {
		var v RoomRenamePayload
		if err := decode(p, &v); err != nil {
			return invalid()
		}
		return h.rooms.get(room).renameRoom(ctx, cmd, v.Name)
	}},
	CmdMemberKick: {true, func(ctx context.Context, h *Hub, cmd Cmd, room string, p json.RawMessage) error {
		var v UserPayload
		if err := decode(p, &v); err != nil || v.UserID == "" {
			return invalid()
		}
		return h.rooms.get(room).kick(ctx, cmd, v.UserID)
	}},
	CmdOwnerTransfer: {true, func(ctx context.Context, h *Hub, cmd Cmd, room string, p json.RawMessage) error {
		var v UserPayload
		if err := decode(p, &v); err != nil || v.UserID == "" {
			return invalid()
		}
		return h.rooms.get(room).transfer(ctx, cmd, v.UserID)
	}},
	CmdAttachmentDelete: {true, func(ctx context.Context, h *Hub, cmd Cmd, room string, p json.RawMessage) error {
		var v AttachmentPayload
		if err := decode(p, &v); err != nil || v.AttachmentID == "" {
			return invalid()
		}
		return h.rooms.get(room).deleteAttachment(ctx, cmd, v.AttachmentID)
	}},
	CmdRoomDissolve: {true, func(ctx context.Context, h *Hub, cmd Cmd, room string, _ json.RawMessage) error {
		return h.rooms.get(room).dissolve(ctx, cmd)
	}},
	CmdElectionNominate: {true, func(ctx context.Context, h *Hub, cmd Cmd, room string, p json.RawMessage) error {
		var v NominatePayload
		if err := decode(p, &v); err != nil || v.ElectionID == "" {
			return invalid()
		}
		return h.rooms.get(room).nominate(ctx, cmd, v.ElectionID)
	}},
	CmdElectionVote: {true, func(ctx context.Context, h *Hub, cmd Cmd, room string, p json.RawMessage) error {
		var v VotePayload
		if err := decode(p, &v); err != nil || v.ElectionID == "" || v.CandidateID == nil {
			return invalid()
		}
		var cand *string
		if err := json.Unmarshal(v.CandidateID, &cand); err != nil {
			return invalid()
		}
		return h.rooms.get(room).vote(ctx, cmd, v.ElectionID, v.Round, cand)
	}},
}

func invalid() error { return apperr.ErrInvalid("命令参数无效") }

// decode requires a JSON object payload.
func decode(payload json.RawMessage, target any) error {
	if !bytes.HasPrefix(bytes.TrimSpace(payload), []byte("{")) {
		return invalid()
	}
	return json.Unmarshal(payload, target)
}

func bannedErr(expires time.Time) *apperr.APIError {
	e := apperr.Err(apperr.ApiErrCodeBanned, "已被移出该会话，暂时不能加入")
	e.RetryAt = &expires
	return e
}

func inviteUsed() error {
	return apperr.Err(apperr.ApiErrCodeInviteUsed, "邀请已使用，请获取新链接")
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

func validNickname(nickname string) (string, error) {
	nickname = strings.TrimSpace(nickname)
	if c := utf8.RuneCountInString(nickname); c < 1 || c > 64 {
		return "", apperr.ErrInvalid("昵称需为 1-64 个字符")
	}
	return nickname, nil
}

// ValidClientID checks client message/submission ids: 1..128 opaque bytes.
func ValidClientID(id string) bool { return len(id) >= 1 && len(id) <= 128 }

const maxRoomNameRunes = 40
