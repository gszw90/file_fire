// Package repo holds every database access, one repository per table, on
// GORM. Failures are wrapped as storage_unavailable; "not found" is a nil
// result, never an error.
package repo

import (
	"github.com/google/wire"
	"gorm.io/gorm"
)

// ProviderSet provides every repository and the Repos bundle from a *gorm.DB.
var ProviderSet = wire.NewSet(
	NewUserRepo,
	NewRoomRepo,
	NewMemberRepo,
	NewInvitationRepo,
	NewMessageRepo,
	NewAttachmentRepo,
	NewBanRepo,
	NewElectionRepo,
	wire.Struct(new(Repos), "*"),
)

type Repos struct {
	User       *UserRepo
	Room       *RoomRepo
	Member     *MemberRepo
	Invitation *InvitationRepo
	Message    *MessageRepo
	Attachment *AttachmentRepo
	Ban        *BanRepo
	Election   *ElectionRepo
}

// NewRepos binds every repository to db (or to a transaction).
func NewRepos(db *gorm.DB) *Repos {
	return &Repos{
		User:       NewUserRepo(db),
		Room:       NewRoomRepo(db),
		Member:     NewMemberRepo(db),
		Invitation: NewInvitationRepo(db),
		Message:    NewMessageRepo(db),
		Attachment: NewAttachmentRepo(db),
		Ban:        NewBanRepo(db),
		Election:   NewElectionRepo(db),
	}
}
