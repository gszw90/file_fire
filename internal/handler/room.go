package handler

import (
	"file_fire/internal/dto"
	"file_fire/internal/middleware"
	"file_fire/internal/service"

	"github.com/gin-gonic/gin"
)

type RoomHandler struct{ svc *service.RoomService }

func NewRoomHandler(svc *service.RoomService) *RoomHandler { return &RoomHandler{svc: svc} }

func (h *RoomHandler) List(c *gin.Context) {
	user, err := middleware.UserOf(c)
	if err != nil {
		fail(c, err)
		return
	}
	rooms, err := h.svc.ListRooms(c.Request.Context(), user.UserID)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, gin.H{"rooms": rooms})
}

func (h *RoomHandler) CreateInvite(c *gin.Context) {
	var req dto.RoomPath
	if !bindRequest(c, &req, false) {
		return
	}
	user, err := middleware.UserOf(c)
	if err != nil {
		fail(c, err)
		return
	}
	url, err := h.svc.CreateInvite(c.Request.Context(), user.UserID, req.RoomID, c.GetHeader("Origin"))
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, gin.H{"url": url})
}
