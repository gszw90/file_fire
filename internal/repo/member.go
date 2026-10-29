package repo

import (
	"context"
	"errors"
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
func (r *MemberRepo) info(ctx context.Context) *gorm.DB {
	return r.GetDB(ctx).Table("members AS m").Select("m.room_id, m.user_id, u.nickname, m.offline_since").
		Joins("JOIN users AS u ON u.id = m.user_id")
}

// List returns the room's members in join order.
func (r *MemberRepo) List(ctx context.Context, roomID string) ([]model.MemberInfo, error) {
	members := []model.MemberInfo{}
	err := r.info(ctx).Where("m.room_id = ?", roomID).Order("m.joined_at, m.user_id").Find(&members).Error
	return members, err
}

// Get returns nil when userID is not a member.
func (r *MemberRepo) Get(ctx context.Context, roomID, userID string) (*model.MemberInfo, error) {
	var member model.MemberInfo
	err := r.info(ctx).Where("m.room_id = ? AND m.user_id = ?", roomID, userID).Take(&member).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &member, nil
}

func (r *MemberRepo) Exists(ctx context.Context, roomID, userID string) (bool, error) {
	return r.BaseRepo.Exists(r.GetDB(ctx).Where("room_id = ? AND user_id = ?", roomID, userID))
}

func (r *MemberRepo) UserIDs(ctx context.Context, roomID string) ([]string, error) {
	return r.BaseRepo.Column(r.GetDB(ctx).Where("room_id = ?", roomID), "user_id")
}

func (r *MemberRepo) RoomIDs(ctx context.Context, userID string) ([]string, error) {
	return r.BaseRepo.Column(r.GetDB(ctx).Where("user_id = ?", userID), "room_id")
}

func (r *MemberRepo) Create(ctx context.Context, roomID, userID string, now time.Time) error {
	return r.CreateWithTx(ctx, r.GetDB(ctx), &model.Member{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: roomID, UserID: userID, JoinedAt: now})
}

func (r *MemberRepo) CreateWithTx(ctx context.Context, tx *gorm.DB, member *model.Member) error {
	return tx.WithContext(ctx).Model(new(model.Member)).Create(member).Error
}

func (r *MemberRepo) Delete(ctx context.Context, roomID, userID string) error {
	return r.DeleteWithTx(ctx, r.GetDB(ctx), roomID, userID)
}

func (r *MemberRepo) DeleteWithTx(ctx context.Context, tx *gorm.DB, roomID, userID string) error {
	return tx.WithContext(ctx).Model(new(model.Member)).Where("room_id = ? AND user_id = ?", roomID, userID).Delete(&model.Member{}).Error
}

func (r *MemberRepo) DeleteByRoom(ctx context.Context, roomID string) error {
	return r.DeleteByRoomWithTx(ctx, r.GetDB(ctx), roomID)
}

func (r *MemberRepo) DeleteByRoomWithTx(ctx context.Context, tx *gorm.DB, roomID string) error {
	return tx.WithContext(ctx).Model(new(model.Member)).Where("room_id = ?", roomID).Delete(&model.Member{}).Error
}

func (r *MemberRepo) SetOnline(ctx context.Context, roomID, userID string) error {
	return r.GetDB(ctx).Where("room_id = ? AND user_id = ?", roomID, userID).Update("offline_since", nil).Error
}

// SetOffline reports false when userID is no longer a member.
func (r *MemberRepo) SetOffline(ctx context.Context, roomID, userID string, at time.Time) (bool, error) {
	tx := r.GetDB(ctx).Where("room_id = ? AND user_id = ?", roomID, userID).Update("offline_since", model.TS(at))
	return tx.RowsAffected > 0, tx.Error
}

// InLiveRooms lists the members of rooms with someone shown online (startup recovery).
func (r *MemberRepo) InLiveRooms(ctx context.Context) ([]model.MemberInfo, error) {
	members := []model.MemberInfo{}
	err := r.info(ctx).Where("m.room_id IN (?)", liveRooms(ctx, r.GetDB(ctx))).Find(&members).Error
	return members, err
}

// SetLiveRoomsOffline marks every member of live rooms disconnected (startup recovery).
func (r *MemberRepo) SetLiveRoomsOffline(ctx context.Context, at time.Time) error {
	return r.SetLiveRoomsOfflineWithTx(ctx, r.GetDB(ctx), at)
}

func (r *MemberRepo) SetLiveRoomsOfflineWithTx(ctx context.Context, tx *gorm.DB, at time.Time) error {
	return tx.WithContext(ctx).Model(new(model.Member)).Where("room_id IN (?)", liveRooms(ctx, tx)).Update("offline_since", model.TS(at)).Error
}
