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
func (repo *MemberRepo) info(ctx context.Context) *gorm.DB {
	return repo.GetDB(ctx).Table("members AS m").Select("m.room_id, m.user_id, u.nickname, m.offline_since").
		Joins("JOIN users AS u ON u.id = m.user_id")
}

// List returns the room's members in join order.
func (repo *MemberRepo) List(ctx context.Context, roomID string) ([]model.MemberInfo, error) {
	members := []model.MemberInfo{}
	err := repo.info(ctx).Where("m.room_id = ?", roomID).Order("m.joined_at, m.user_id").Find(&members).Error
	return members, err
}

// Get returns nil when userID is not a member.
func (repo *MemberRepo) Get(ctx context.Context, roomID, userID string) (*model.MemberInfo, error) {
	var member model.MemberInfo
	err := repo.info(ctx).Where("m.room_id = ? AND m.user_id = ?", roomID, userID).Take(&member).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &member, nil
}

func (repo *MemberRepo) Exists(ctx context.Context, roomID, userID string) (bool, error) {
	return repo.BaseRepo.Exists(repo.GetDB(ctx).Where("room_id = ? AND user_id = ?", roomID, userID))
}

func (repo *MemberRepo) UserIDs(ctx context.Context, roomID string) ([]string, error) {
	return repo.BaseRepo.Column(repo.GetDB(ctx).Where("room_id = ?", roomID), "user_id")
}

func (repo *MemberRepo) RoomIDs(ctx context.Context, userID string) ([]string, error) {
	return repo.BaseRepo.Column(repo.GetDB(ctx).Where("user_id = ?", userID), "room_id")
}

func (repo *MemberRepo) Create(ctx context.Context, roomID, userID string, now time.Time) error {
	return repo.CreateWithTx(ctx, repo.GetDB(ctx), &model.Member{Base: model.Base{ID: model.NewID(), CreatedAt: now}, RoomID: roomID, UserID: userID, JoinedAt: now})
}

func (repo *MemberRepo) CreateWithTx(ctx context.Context, tx *gorm.DB, member *model.Member) error {
	return tx.WithContext(ctx).Model(new(model.Member)).Create(member).Error
}

func (repo *MemberRepo) Delete(ctx context.Context, roomID, userID string) error {
	return repo.DeleteWithTx(ctx, repo.GetDB(ctx), roomID, userID)
}

func (repo *MemberRepo) DeleteWithTx(ctx context.Context, tx *gorm.DB, roomID, userID string) error {
	return tx.WithContext(ctx).Model(new(model.Member)).Where("room_id = ? AND user_id = ?", roomID, userID).Delete(&model.Member{}).Error
}

func (repo *MemberRepo) DeleteByRoom(ctx context.Context, roomID string) error {
	return repo.DeleteByRoomWithTx(ctx, repo.GetDB(ctx), roomID)
}

func (repo *MemberRepo) DeleteByRoomWithTx(ctx context.Context, tx *gorm.DB, roomID string) error {
	return tx.WithContext(ctx).Model(new(model.Member)).Where("room_id = ?", roomID).Delete(&model.Member{}).Error
}

func (repo *MemberRepo) SetOnline(ctx context.Context, roomID, userID string) error {
	return repo.GetDB(ctx).Where("room_id = ? AND user_id = ?", roomID, userID).Update("offline_since", nil).Error
}

// SetOffline reports false when userID is no longer a member.
func (repo *MemberRepo) SetOffline(ctx context.Context, roomID, userID string, at time.Time) (bool, error) {
	tx := repo.GetDB(ctx).Where("room_id = ? AND user_id = ?", roomID, userID).Update("offline_since", model.TS(at))
	return tx.RowsAffected > 0, tx.Error
}

// InLiveRooms lists the members of rooms with someone shown online (startup recovery).
func (repo *MemberRepo) InLiveRooms(ctx context.Context) ([]model.MemberInfo, error) {
	members := []model.MemberInfo{}
	err := repo.info(ctx).Where("m.room_id IN (?)", liveRooms(ctx, repo.GetDB(ctx))).Find(&members).Error
	return members, err
}

// SetLiveRoomsOffline marks every member of live rooms disconnected (startup recovery).
func (repo *MemberRepo) SetLiveRoomsOffline(ctx context.Context, at time.Time) error {
	return repo.SetLiveRoomsOfflineWithTx(ctx, repo.GetDB(ctx), at)
}

func (repo *MemberRepo) SetLiveRoomsOfflineWithTx(ctx context.Context, tx *gorm.DB, at time.Time) error {
	return tx.WithContext(ctx).Model(new(model.Member)).Where("room_id IN (?)", liveRooms(ctx, tx)).Update("offline_since", model.TS(at)).Error
}
