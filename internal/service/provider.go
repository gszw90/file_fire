// Package service holds the request logic of each HTTP handler module, one
// service per module. Room runtime state (presence, broadcasts, upload
// batches, transfers) is reached only through the websocket.Hub; WebSocket
// commands live in websocket/command.go.
package service

import "github.com/google/wire"

// ProviderSet provides every service and the Services bundle.
var ProviderSet = wire.NewSet(
	NewIdentityService,
	NewRoomService,
	NewMessageService,
	NewUploadService,
	NewAttachmentService,
	wire.Struct(new(Services), "*"),
)

type Services struct {
	Identity   *IdentityService
	Room       *RoomService
	Message    *MessageService
	Upload     *UploadService
	Attachment *AttachmentService
}
