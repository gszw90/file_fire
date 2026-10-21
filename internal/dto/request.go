package dto

import "encoding/json"

// Request payloads decoded by the HTTP and WebSocket layers.

type BatchItemRequest struct {
	ClientMessageID string `json:"client_message_id"`
	Name            string `json:"name"`
	SizeBytes       int64  `json:"size_bytes"`
}

type BatchRequest struct {
	SubmissionID string             `json:"submission_id"`
	ConnectionID string             `json:"connection_id"`
	Items        []BatchItemRequest `json:"items"`
}

// HistoryQuery has exactly one of Before, After, Around set.
type HistoryQuery struct {
	Before, After, Around *int64
	Limit                 int
}

// DeviceTraits are the browser features sent with room.join (ws-protocol.md).
// Pointers distinguish missing fields; raw values are never persisted.
type DeviceTraits struct {
	UserAgent *string   `json:"user_agent"`
	Language  *string   `json:"language"`
	Languages *[]string `json:"languages"`
	TimeZone  *string   `json:"time_zone"`
	Screen    *struct {
		Width      *float64 `json:"width"`
		Height     *float64 `json:"height"`
		ColorDepth *float64 `json:"color_depth"`
	} `json:"screen"`
	DevicePixelRatio    *float64        `json:"device_pixel_ratio"`
	HardwareConcurrency json.RawMessage `json:"hardware_concurrency"` // number | null, required
	Platform            json.RawMessage `json:"platform"`             // string | null, required
}

// HTTP request bindings, decoded by gin: `uri` from route params, `form`
// from the query string, `json` from the body, checked by `binding` rules.
// 9007199254740991 is the largest integer exact in JavaScript.

type RoomPath struct {
	RoomID string `uri:"id" binding:"required"`
}

type HistoryRequest struct {
	RoomID    string `uri:"id" binding:"required"`
	BeforeSeq *int64 `form:"before_seq" binding:"omitempty,min=1,max=9007199254740991"`
	AfterSeq  *int64 `form:"after_seq" binding:"omitempty,min=0,max=9007199254740991"`
	AroundSeq *int64 `form:"around_seq" binding:"omitempty,min=1,max=9007199254740991"`
	Limit     int    `form:"limit,default=50"`
}

type SearchRequest struct {
	RoomID string `uri:"id" binding:"required"`
	Q      string `form:"q"`
	Cursor *int64 `form:"cursor" binding:"omitempty,min=1,max=9007199254740991"`
	Limit  int    `form:"limit,default=20"`
}

// CreateBatchRequest is the upload batch body plus the room from the path.
type CreateBatchRequest struct {
	RoomID string `uri:"id" json:"-" form:"-" binding:"required"`
	BatchRequest
}

type BatchPath struct {
	RoomID  string `uri:"id" binding:"required"`
	BatchID string `uri:"batch_id" binding:"required"`
}

type PutItemRequest struct {
	RoomID   string `uri:"id" binding:"required"`
	BatchID  string `uri:"batch_id" binding:"required"`
	UploadID string `uri:"upload_id" binding:"required"`
}

type AttachmentPath struct {
	RoomID       string `uri:"id" binding:"required"`
	AttachmentID string `uri:"attachment_id" binding:"required"`
}
