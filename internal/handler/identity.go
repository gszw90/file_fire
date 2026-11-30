// Package handler holds the HTTP controllers, one struct per module. They
// bind requests with gin, call the service and render dto responses.
package handler

import (
	"net/http"
	"time"

	"file_fire/internal/config"
	"file_fire/internal/middleware"
	"file_fire/internal/service"

	"github.com/gin-gonic/gin"
)

type IdentityHandler struct {
	svc *service.IdentityService
	cfg config.Config
}

func NewIdentityHandler(svc *service.IdentityService, cfg config.Config) *IdentityHandler {
	return &IdentityHandler{svc: svc, cfg: cfg}
}

// Ensure is idempotent: an existing valid cookie keeps its user; otherwise a
// new anonymous user is created and the cookie issued.
func (h *IdentityHandler) Ensure(c *gin.Context) {
	u, newCred, err := h.svc.EnsureIdentity(c.Request.Context(), middleware.Credential(c.Request))
	if err != nil {
		fail(c, err)
		return
	}
	if newCred != "" {
		secure := c.Request.TLS != nil || (h.cfg.SecureCookies() && c.GetHeader("Origin") == h.cfg.PublicOrigin())
		http.SetCookie(c.Writer, &http.Cookie{
			Name:     middleware.CookieName,
			Value:    newCred,
			Path:     "/",
			MaxAge:   int((365 * 24 * time.Hour).Seconds()),
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   secure,
		})
	}
	ok(c, u)
}
