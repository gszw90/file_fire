package dto

import (
	"encoding/json"
	apperr "file_fire/internal/errors"
	"time"
)

// Wire types from contracts/types.md. Collections are never nil when encoded.

type Envelope struct {
	V         int             `json:"v"`
	Type      string          `json:"type"`
	RequestID string          `json:"request_id,omitempty"`
	RoomID    string          `json:"room_id,omitempty"`
	Payload   json.RawMessage `json:"payload"`
}

type Sender struct {
	UserID   string `json:"user_id"`
	Nickname string `json:"nickname"`
}

type Attachment struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	SizeBytes    int64  `json:"size_bytes"`
	MediaType    string `json:"media_type"`
	Previewable  bool   `json:"previewable"`
	DownloadPath string `json:"download_path"`
	PreviewPath  string `json:"preview_path"`
}

type ChatMessage struct {
	ID              string      `json:"id"`
	RoomID          string      `json:"room_id"`
	Seq             int64       `json:"seq"`
	Kind            string      `json:"kind"`
	Sender          *Sender     `json:"sender"`
	Text            string      `json:"text"`
	Attachment      *Attachment `json:"attachment"`
	ClientMessageID string      `json:"client_message_id"`
	SubmissionID    string      `json:"submission_id"`
	CreatedAt       time.Time   `json:"created_at"`
}

type Member struct {
	UserID       string     `json:"user_id"`
	Nickname     string     `json:"nickname"`
	Online       bool       `json:"online"`
	OfflineSince *time.Time `json:"offline_since"`
}

type ElectionState struct {
	ID                string     `json:"id"`
	Phase             string     `json:"phase"`
	Round             int        `json:"round"`
	Deadline          *time.Time `json:"deadline"`
	CandidateIDs      []string   `json:"candidate_ids"`
	EligibleVoterIDs  []string   `json:"eligible_voter_ids"`
	CompletedVoterIDs []string   `json:"completed_voter_ids"`
	MyChoice          *string    `json:"my_choice"`
	MyVoted           bool       `json:"my_voted"`
}

type RoomSnapshot struct {
	RoomID           string         `json:"room_id"`
	Name             string         `json:"name"`
	Status           string         `json:"status"`
	OwnerID          *string        `json:"owner_id"`
	OwnerOnline      bool           `json:"owner_online"`
	LastMessageSeq   int64          `json:"last_message_seq"`
	Members          []Member       `json:"members"`
	UsedBytes        int64          `json:"used_bytes"`
	MaxFileBytes     int64          `json:"max_file_bytes"`
	MaxRoomBytes     int64          `json:"max_room_bytes"`
	UploadingUserIDs []string       `json:"uploading_user_ids"`
	Election         *ElectionState `json:"election"`
}

type UploadBatch struct {
	BatchID      string       `json:"batch_id"`
	SubmissionID string       `json:"submission_id"`
	ConnectionID string       `json:"connection_id"`
	Items        []UploadItem `json:"items"`
}

type UploadItem struct {
	UploadID        string           `json:"upload_id"`
	ClientMessageID string           `json:"client_message_id"`
	Name            string           `json:"name"`
	SizeBytes       int64            `json:"size_bytes"`
	Status          string           `json:"status"`
	Message         *ChatMessage     `json:"message"`
	Error           *apperr.APIError `json:"error"`
}

type RoomSummary struct {
	RoomID        string     `json:"room_id"`
	Name          string     `json:"name"`
	OwnerID       *string    `json:"owner_id"`
	OnlineCount   int        `json:"online_count"`
	LastMessageAt *time.Time `json:"last_message_at"`
}

type User struct {
	UserID   string `json:"user_id"`
	Nickname string `json:"nickname"`
}

type SearchHit struct {
	Seq       int64     `json:"seq"`
	MessageID string    `json:"message_id"`
	Kind      string    `json:"kind"`
	Sender    *Sender   `json:"sender"`
	CreatedAt time.Time `json:"created_at"`
	Snippet   string    `json:"snippet"`
	FileName  *string   `json:"file_name"`
}

type HistoryPage struct {
	Messages []ChatMessage `json:"messages"`
	HasOlder bool          `json:"has_older"`
	HasNewer bool          `json:"has_newer"`
}

type SearchPage struct {
	Hits       []SearchHit `json:"hits"`
	NextCursor *string     `json:"next_cursor"`
}

type ElectionResult struct {
	ElectionID string       `json:"election_id"`
	Round      int          `json:"round"`
	Outcome    string       `json:"outcome"` // elected | next_round | random
	WinnerID   *string      `json:"winner_id"`
	Tally      []TallyEntry `json:"tally"`
}

type TallyEntry struct {
	CandidateID string `json:"candidate_id"`
	Votes       int    `json:"votes"`
}

// Upload item states.
const (
	ItemPending   = "pending"
	ItemUploading = "uploading"
	ItemSucceeded = "succeeded"
	ItemFailed    = "failed"
)
