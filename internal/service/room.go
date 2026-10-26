package service

import (
	"context"
	"file_fire/internal/dto"
	"file_fire/internal/repo"
	"file_fire/internal/websocket"
)

type RoomService struct {
	hub   *websocket.Hub
	rooms *repo.UserRoomRepo
}

func NewRoomService(hub *websocket.Hub, rooms *repo.UserRoomRepo) *RoomService {
	return &RoomService{hub: hub, rooms: rooms}
}

// ListRooms returns the caller's rooms, excluding destroyed or expired ones.
// Listing never changes presence.
func (s *RoomService) ListRooms(ctx context.Context, userID string) ([]dto.RoomSummary, error) {
	rooms, err := s.rooms.ListForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := []dto.RoomSummary{}
	for _, r := range rooms {
		if s.hub.Expired(r.EmptySince) {
			continue
		}
		sum := dto.RoomSummary{RoomID: r.RoomID, Name: r.Name, OwnerID: dto.Ptr(r.OwnerID), LastMessageAt: dto.TimePtr(r.LastMessageAt)}
		if sum.OnlineCount, err = s.hub.OnlineCount(ctx, r.RoomID); err != nil {
			return nil, err
		}
		out = append(out, sum)
	}
	return out, nil
}

// CreateInvite generates a new independent one-time invitation (members only).
// The plaintext secret is returned once and never stored.
func (s *RoomService) CreateInvite(ctx context.Context, userID, roomID string) (string, error) {
	return s.hub.CreateInvite(ctx, userID, roomID)
}
