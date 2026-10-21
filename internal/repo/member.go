package repo

import (
	"time"

	"file_fire/internal/model"

	"gorm.io/gorm"
)

type MemberRepo struct{ *BaseRepo[*model.Member] }

func NewMemberRepo(db *gorm.DB) *MemberRepo {
	return &MemberRepo{
		BaseRepo: NewBaseRepo[*model.Member](db),
	}
}

func (r MemberRepo) members() *gorm.DB { return r.db.Model(&model.Member{}) }

// info selects memberships joined with the user's current nickname.
func (r MemberRepo) info() *gorm.DB {
	return r.db.Table("members AS m").Select("m.room_id, m.user_id, u.nickname, m.offline_since").
		Joins("JOIN users AS u ON u.id = m.user_id")
}

// List returns the room's members in join order.
func (r MemberRepo) List(roomID string) ([]model.MemberInfo, error) {
	return all[model.MemberInfo](r.info().Where("m.room_id = ?", roomID).Order("m.joined_at, m.user_id"))
}

// Get returns nil when userID is not a member.
func (r MemberRepo) Get(roomID, userID string) (*model.MemberInfo, error) {
	return first[model.MemberInfo](r.info().Where("m.room_id = ? AND m.user_id = ?", roomID, userID))
}

func (r MemberRepo) Exists(roomID, userID string) (bool, error) {
	return exists(r.members().Where("room_id = ? AND user_id = ?", roomID, userID))
}

func (r MemberRepo) UserIDs(roomID string) ([]string, error) {
	return column(r.members().Where("room_id = ?", roomID), "user_id")
}

func (r MemberRepo) RoomIDs(userID string) ([]string, error) {
	return column(r.members().Where("user_id = ?", userID), "room_id")
}

func (r MemberRepo) Create(roomID, userID string, now time.Time) error {
	return wrap(r.db.Create(&model.Member{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: roomID, UserID: userID, JoinedAt: now}))
}

func (r MemberRepo) Delete(roomID, userID string) error {
	return wrap(r.db.Where("room_id = ? AND user_id = ?", roomID, userID).Delete(&model.Member{}))
}

func (r MemberRepo) DeleteByRoom(roomID string) error {
	return wrap(r.db.Where("room_id = ?", roomID).Delete(&model.Member{}))
}

func (r MemberRepo) SetOnline(roomID, userID string) error {
	return wrap(r.members().Where("room_id = ? AND user_id = ?", roomID, userID).Update("offline_since", nil))
}

// SetOffline reports false when userID is no longer a member.
func (r MemberRepo) SetOffline(roomID, userID string, at time.Time) (bool, error) {
	n, err := affected(r.members().Where("room_id = ? AND user_id = ?", roomID, userID).Update("offline_since", model.TS(at)))
	return n > 0, err
}

// InLiveRooms lists the members of rooms with someone shown online (startup recovery).
func (r MemberRepo) InLiveRooms() ([]model.MemberInfo, error) {
	return all[model.MemberInfo](r.info().Where("m.room_id IN (?)", NewRoomRepo(r.db).liveRooms()))
}

// SetLiveRoomsOffline marks every member of live rooms disconnected (startup recovery).
func (r MemberRepo) SetLiveRoomsOffline(at time.Time) error {
	return wrap(r.members().Where("room_id IN (?)", NewRoomRepo(r.db).liveRooms()).Update("offline_since", model.TS(at)))
}
