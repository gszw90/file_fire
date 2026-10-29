package service

import (
	"context"
	"math/rand/v2"

	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/model"
	"file_fire/internal/repo"
	"file_fire/internal/websocket"
)

var (
	nickAdjectives = []string{"安静的", "快乐的", "勇敢的", "聪明的", "温柔的", "机灵的", "可爱的", "认真的", "闪亮的", "悠闲的", "热情的", "淡定的", "好奇的", "活泼的", "沉稳的", "迷糊的"}
	nickAnimals    = []string{"熊猫", "海豚", "狐狸", "企鹅", "松鼠", "猫头鹰", "考拉", "刺猬", "鲸鱼", "水獭", "小鹿", "兔子", "柴犬", "仓鼠", "海獭", "麻雀"}
)

func randomNickname() string {
	return nickAdjectives[rand.IntN(len(nickAdjectives))] + nickAnimals[rand.IntN(len(nickAnimals))]
}

func unauthenticated(msg string) error { return apperr.Err(apperr.ApiErrCodeUnauthenticated, msg) }

type IdentityService struct {
	hub   *websocket.Hub
	users *repo.UserRepo
}

func NewIdentityService(hub *websocket.Hub, users *repo.UserRepo) *IdentityService {
	return &IdentityService{hub: hub, users: users}
}

// Identify returns the user for a cookie credential, or unauthenticated.
func (s *IdentityService) Identify(ctx context.Context, credential string) (dto.User, error) {
	if credential == "" {
		return dto.User{}, unauthenticated("需要身份")
	}
	user, err := s.users.ByCredentialHash(ctx, model.HashSecret(credential))
	if err != nil {
		return dto.User{}, err
	}
	if user == nil {
		return dto.User{}, unauthenticated("身份无效")
	}
	return dto.User{UserID: user.ID, Nickname: user.Nickname}, nil
}

// EnsureIdentity reuses the credential's user or creates a new anonymous user.
// newCredential is non-empty only when a cookie must be (re)issued.
func (s *IdentityService) EnsureIdentity(ctx context.Context, credential string) (user dto.User, newCredential string, err error) {
	if user, err = s.Identify(ctx, credential); err == nil {
		return user, "", nil
	}
	if apperr.AsAPIError(err).Code != apperr.ApiErrCodeUnauthenticated {
		return dto.User{}, "", err
	}
	newCredential = model.NewSecret()
	newUser := model.User{
		Base: model.Base{
			ID:        model.NewID(),
			CreatedAt: s.hub.Now(),
		},
		CredentialHash: model.HashSecret(newCredential),
		Nickname:       randomNickname(),
	}
	if err := s.users.Create(ctx, &newUser); err != nil {
		return dto.User{}, "", err
	}
	return dto.User{UserID: newUser.ID, Nickname: newUser.Nickname}, newCredential, nil
}
