package handler

import (
	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/middleware"
	"file_fire/internal/service"

	"github.com/gin-gonic/gin"
)

// MessageHandler serves history pages and search.
type MessageHandler struct{ svc *service.MessageService }

func NewMessageHandler(svc *service.MessageService) *MessageHandler { return &MessageHandler{svc: svc} }

func (h *MessageHandler) History(c *gin.Context) {
	var req dto.HistoryRequest
	if !bindRequest(c, &req, false) {
		return
	}
	modes := 0
	for _, p := range []*int64{req.BeforeSeq, req.AfterSeq, req.AroundSeq} {
		if p != nil {
			modes++
		}
	}
	if modes != 1 {
		fail(c, apperr.ErrInvalid("需要且只能使用一种游标"))
		return
	}
	user, err := middleware.UserOf(c)
	if err != nil {
		fail(c, err)
		return
	}
	page, err := h.svc.History(c.Request.Context(), user.UserID, req.RoomID,
		dto.HistoryQuery{Before: req.BeforeSeq, After: req.AfterSeq, Around: req.AroundSeq, Limit: req.Limit})
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, page)
}

func (h *MessageHandler) Search(c *gin.Context) {
	var req dto.SearchRequest
	if !bindRequest(c, &req, false) {
		return
	}
	user, err := middleware.UserOf(c)
	if err != nil {
		fail(c, err)
		return
	}
	page, err := h.svc.Search(c.Request.Context(), user.UserID, req)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, page)
}
