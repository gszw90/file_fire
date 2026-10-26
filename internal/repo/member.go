package repo

import (
	"context"
	"time"

	"file_fire/internal/model"

	"gorm.io/gorm"
)

type MemberRepo struct{ *BaseRepo[model.Member] }

func NewMemberRepo(db *gorm.DB) *MemberRepo {
	return &MemberRepo{
		BaseRepo: NewBaseRepo[model.Member](db),
	}
}

// info selects memberships joined with the user's current nickname.
func (r MemberRepo) info(ctx context.Context) *gorm.DB {
	return r.GetDB(ctx).Table("members AS m").Select("m.room_id, m.user_id, u.nickname, m.offline_since").
		Joins("JOIN users AS u ON u.id = m.user_id")
}

// List returns the room's members in join order.
func (r MemberRepo) List(ctx context.Context, roomID string) ([]model.MemberInfo, error) {
	return NewBaseRepo[model.MemberInfo](r.GetDB(ctx)).All(ctx, r.info(ctx).Where("m.room_id = ?", roomID).Order("m.joined_at, m.user_id"))
}

// Get returns nil when userID is not a member.
func (r MemberRepo) Get(ctx context.Context, roomID, userID string) (*model.MemberInfo, error) {
	return NewBaseRepo[model.MemberInfo](r.GetDB(ctx)).First(ctx, r.info(ctx).Where("m.room_id = ? AND m.user_id = ?", roomID, userID))
}

func (r MemberRepo) Exists(ctx context.Context, roomID, userID string) (bool, error) {
	return r.BaseRepo.Exists(ctx, r.GetDB(ctx).Where("room_id = ? AND user_id = ?", roomID, userID))
}

func (r MemberRepo) UserIDs(ctx context.Context, roomID string) ([]string, error) {
	return r.BaseRepo.Column(ctx, r.GetDB(ctx).Where("room_id = ?", roomID), "user_id")
}

func (r MemberRepo) RoomIDs(ctx context.Context, userID string) ([]string, error) {
	return r.BaseRepo.Column(ctx, r.GetDB(ctx).Where("user_id = ?", userID), "room_id")
}

func (r MemberRepo) Create(ctx context.Context, roomID, userID string, now time.Time) error {
	return r.Wrap(r.GetDB(ctx).Create(&model.Member{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: roomID, UserID: userID, JoinedAt: now}))
}

func (r MemberRepo) Delete(ctx context.Context, roomID, userID string) error {
	return r.Wrap(r.GetDB(ctx).Where("room_id = ? AND user_id = ?", roomID, userID).Delete(&model.Member{}))
}

func (r MemberRepo) DeleteByRoom(ctx context.Context, roomID string) error {
	return r.Wrap(r.GetDB(ctx).Where("room_id = ?", roomID).Delete(&model.Member{}))
}

func (r MemberRepo) SetOnline(ctx context.Context, roomID, userID string) error {
	return r.Wrap(r.GetDB(ctx).Where("room_id = ? AND user_id = ?", roomID, userID).Update("offline_since", nil))
}

// SetOffline reports false when userID is no longer a member.
func (r MemberRepo) SetOffline(ctx context.Context, roomID, userID string, at time.Time) (bool, error) {
	n, err := r.Affected(r.GetDB(ctx).Where("room_id = ? AND user_id = ?", roomID, userID).Update("offline_since", model.TS(at)))
	return n > 0, err
}

// InLiveRooms lists the members of rooms with someone shown online (startup recovery).
func (r MemberRepo) InLiveRooms(ctx context.Context) ([]model.MemberInfo, error) {
	return NewBaseRepo[model.MemberInfo](r.GetDB(ctx)).All(ctx, r.info(ctx).Where("m.room_id IN (?)", NewRoomRepo(r.GetDB(ctx)).liveRooms(ctx)))
}

// SetLiveRoomsOffline marks every member of live rooms disconnected (startup recovery).
func (r MemberRepo) SetLiveRoomsOffline(ctx context.Context, at time.Time) error {
	return r.Wrap(r.GetDB(ctx).Where("room_id IN (?)", NewRoomRepo(r.GetDB(ctx)).liveRooms(ctx)).Update("offline_since", model.TS(at)))
}
