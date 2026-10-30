package websocket

// message.go is the wire protocol. Every frame:
//
//	{"v":1,"type":"<type>","request_id":"<id>","room_id":"<id>","payload":{...}}
//
// Commands (Cmd*) carry request_id and get command.ack or command.error
// echoing it. Events (Evt*) carry none. All chat content, attachments
// included, arrives as message.created; ChatMessage.Kind tells them apart.

import (
	"encoding/json"
	"fmt"
	"time"

	"file_fire/internal/dto"
)

// Client commands.
const (
	CmdRoomCreate       = "room.create"
	CmdRoomJoin         = "room.join"
	CmdRoomResume       = "room.resume"
	CmdRoomLeave        = "room.leave"
	CmdRoomDissolve     = "room.dissolve"
	CmdRoomRename       = "room.rename"
	CmdMessageSend      = "message.send"
	CmdUserRename       = "user.rename"
	CmdMemberKick       = "member.kick"
	CmdOwnerTransfer    = "owner.transfer"
	CmdElectionNominate = "election.nominate"
	CmdElectionVote     = "election.vote"
	CmdAttachmentDelete = "attachment.delete"
)

// Server events.
const (
	EvtConnectionReady = "connection.ready" // ReadyPayload
	EvtCommandAck      = "command.ack"      // command-specific payload
	EvtCommandError    = "command.error"    // apperr.APIError
	EvtMessageCreated  = "message.created"  // MessagePayload (text/image/file/system)
	EvtMessageUpdated  = "message.updated"  // MessagePayload, same id and seq
	EvtRoomSnapshot    = "room.snapshot"    // dto.RoomSnapshot, personalized per user
	EvtMemberRemoved   = "member.removed"   // MemberRemovedPayload, to the removed user's pages
	EvtRoomDestroyed   = "room.destroyed"   // RoomDestroyedPayload
	EvtRoomsChanged    = "rooms.changed"    // empty; refetch GET /api/rooms
	EvtUserRenamed     = "user.renamed"     // dto.User
	EvtElectionResult  = "election.result"  // dto.ElectionResult
)

// Command payloads.

type JoinPayload struct {
	InviteSecret string `json:"invite_secret"`
	DeviceID     string `json:"device_id"`
}

type SendTextPayload struct {
	ClientMessageID string `json:"client_message_id"`
	SubmissionID    string `json:"submission_id"`
	Text            string `json:"text"`
}

type RenamePayload struct {
	Nickname string `json:"nickname"`
}

type RoomRenamePayload struct {
	Name string `json:"name"`
}

// UserPayload names a target member (kick, transfer).
type UserPayload struct {
	UserID string `json:"user_id"`
}

type AttachmentPayload struct {
	AttachmentID string `json:"attachment_id"`
}

type NominatePayload struct {
	ElectionID string `json:"election_id"`
}

// VotePayload: candidate_id must be present, an id or explicit null (abstain).
type VotePayload struct {
	ElectionID  string          `json:"election_id"`
	Round       int             `json:"round"`
	CandidateID json.RawMessage `json:"candidate_id"`
}

// Event payloads.

type ReadyPayload struct {
	ConnectionID string   `json:"connection_id"`
	User         dto.User `json:"user"`
}

// RoomCreatedPayload acks room.create.
type RoomCreatedPayload struct {
	RoomID string `json:"room_id"`
}

// MessagePayload is message.created and the message.send ack.
type MessagePayload struct {
	Message dto.ChatMessage `json:"message"`
}

type MemberRemovedPayload struct {
	Reason  string     `json:"reason"` // left | kicked
	RetryAt *time.Time `json:"retry_at"`
}

type RoomDestroyedPayload struct {
	Reason string `json:"reason"`
}

// event encodes an envelope once; the bytes are shared by all recipients.
func event(typ, roomID, requestID string, payload any) ([]byte, error) {
	p, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode %s payload: %w", typ, err)
	}
	return json.Marshal(dto.Envelope{V: 1, Type: typ, RequestID: requestID, RoomID: roomID, Payload: p})
}
