// Package repo 提供 GORM 数据访问。
// 底层错误透传，未找到返回 nil。
package repo

import (
	"github.com/google/wire"
	"gorm.io/gorm"
)

// ProviderSet provides every repository and the Repos bundle from a *gorm.DB.
var ProviderSet = wire.NewSet(
	NewUserRepo,
	NewRoomRepo,
	NewUserRoomRepo,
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
	UserRoom   *UserRoomRepo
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
		UserRoom:   NewUserRoomRepo(db),
		Member:     NewMemberRepo(db),
		Invitation: NewInvitationRepo(db),
		Message:    NewMessageRepo(db),
		Attachment: NewAttachmentRepo(db),
		Ban:        NewBanRepo(db),
		Election:   NewElectionRepo(db),
	}
}
