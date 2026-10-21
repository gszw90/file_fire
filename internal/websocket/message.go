package websocket

// message.go defines the WebSocket wire protocol in one place: the envelope
// every frame uses in both directions, every message type and its payload.
//
//	{"v":1,"type":"<type>","request_id":"<id>","room_id":"<id>","payload":{...}}
//
// Client → server frames are commands (Cmd*). Each carries a request_id and
// is answered with command.ack or command.error echoing it. Server → client
// frames are events (Evt*) and carry no request_id. room_id is set whenever
// the frame concerns one room.
//
// Chat content of every kind (text, image, file, system notice) travels as
// message.created; ChatMessage.Kind (model.KindText/Image/File/System) tells
// them apart. Images and files are uploaded over HTTP and announced here.

import (
	"encoding/json"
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
)

// Server events.
const (
	EvtConnectionReady = "connection.ready" // ReadyPayload
	EvtCommandAck      = "command.ack"      // command-specific payload
	EvtCommandError    = "command.error"    // apperr.APIError
	EvtMessageCreated  = "message.created"  // MessagePayload (text/image/file/system)
	EvtRoomSnapshot    = "room.snapshot"    // dto.RoomSnapshot, personalized per user
	EvtRoomPresence    = "room.presence"    // PresencePayload, sent when the online set changes
	EvtMemberJoined    = "member.joined"    // MemberJoinedPayload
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

type NominatePayload struct {
	ElectionID string `json:"election_id"`
}

// VotePayload: candidate_id must be present, an id or explicit null (abstain).
type VotePayload struct {
	ElectionID  string          `json:"election_id"`
	Round       *int            `json:"round"`
	CandidateID json.RawMessage `json:"candidate_id"`
}

// Event payloads.

type ReadyPayload struct {
	ConnectionID string   `json:"connection_id"`
	User         dto.User `json:"user"`
}

// RoomCreatedPayload acks room.create.
type RoomCreatedPayload struct {
	RoomID    string `json:"room_id"`
	InviteURL string `json:"invite_url"`
}

// MessagePayload is message.created and the message.send ack.
type MessagePayload struct {
	Message dto.ChatMessage `json:"message"`
}

// PresencePayload lists members shown online (connected or within grace).
type PresencePayload struct {
	OnlineCount   int      `json:"online_count"`
	OnlineUserIDs []string `json:"online_user_ids"`
}

type MemberJoinedPayload struct {
	User dto.User `json:"user"`
}

type MemberRemovedPayload struct {
	Reason  string     `json:"reason"` // left | kicked
	RetryAt *time.Time `json:"retry_at"`
}

type RoomDestroyedPayload struct {
	Reason string `json:"reason"`
}

// event encodes an envelope once; the bytes are shared by all recipients.
func event(typ, roomID, requestID string, payload any) []byte {
	p, err := json.Marshal(payload)
	if err != nil {
		panic(err) // payloads are server-built types
	}
	b, _ := json.Marshal(dto.Envelope{V: 1, Type: typ, RequestID: requestID, RoomID: roomID, Payload: p})
	return b
}
