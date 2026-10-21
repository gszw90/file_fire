package model

type Attachment struct {
	Base
	RoomID         string
	UploaderUserID string
	OriginalName   string
	SizeBytes      int64
	MediaType      string
	Previewable    bool
}
