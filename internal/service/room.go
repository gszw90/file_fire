package service

import (
	"file_fire/internal/dto"
	"file_fire/internal/model"
	"file_fire/internal/repo"
	"file_fire/internal/websocket"
)

type RoomService struct {
	hub         *websocket.Hub
	rooms       *repo.RoomRepo
	invitations *repo.InvitationRepo
}

func NewRoomService(hub *websocket.Hub, rooms *repo.RoomRepo, invitations *repo.InvitationRepo) *RoomService {
	return &RoomService{hub: hub, rooms: rooms, invitations: invitations}
}

// ListRooms returns the caller's rooms, excluding destroyed or expired ones.
// Listing never changes presence.
func (s *RoomService) ListRooms(userID string) ([]dto.RoomSummary, error) {
	rooms, err := s.rooms.ListForUser(userID)
	if err != nil {
		return nil, err
	}
	out := []dto.RoomSummary{}
	for _, r := range rooms {
		if s.hub.Expired(r.EmptySince) {
			continue
		}
		sum := dto.RoomSummary{RoomID: r.RoomID, Name: r.Name, OwnerID: dto.Ptr(r.OwnerID), LastMessageAt: dto.TimePtr(r.LastMessageAt)}
		if sum.OnlineCount, err = s.hub.OnlineCount(r.RoomID); err != nil {
			return nil, err
		}
		out = append(out, sum)
	}
	return out, nil
}

// CreateInvite generates a new independent one-time invitation (members only).
// The plaintext secret is returned once and never stored.
func (s *RoomService) CreateInvite(userID, roomID string) (string, error) {
	secret := model.NewSecret()
	err := s.hub.WithMember(roomID, userID, func(*websocket.Room) error {
		return s.invitations.Create(roomID, model.HashSecret(secret), userID, s.hub.Now())
	})
	if err != nil {
		return "", err
	}
	return s.hub.Config().InviteURL(roomID, secret), nil
}
