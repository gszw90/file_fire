// Package middleware holds the cross-cutting gin middleware: no-store and
// access logging, Origin checks and cookie identity.
package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"

	"github.com/gin-gonic/gin"
)

// CookieName holds the anonymous browser credential (HttpOnly).
const CookieName = "file_fire_identity"

// noStoreWriter re-applies Cache-Control: no-store at header-write time, so
// error paths that strip headers (e.g. ServeContent's 416) keep it.
type noStoreWriter struct{ gin.ResponseWriter }

func (w noStoreWriter) WriteHeader(code int) {
	w.Header().Set("Cache-Control", "no-store")
	w.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the connection deadlines.
func (w noStoreWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// NoStore marks every business response non-cacheable and logs it without
// bodies, query strings or credentials.
func NoStore(c *gin.Context) {
	start := time.Now()
	c.Header("Cache-Control", "no-store")
	c.Writer = noStoreWriter{c.Writer}
	c.Next()
	route := c.FullPath()
	if route == "" {
		route = c.Request.URL.Path
	}
	slog.Info("http", "method", c.Request.Method, "route", route, "status", c.Writer.Status(), "ms", time.Since(start).Milliseconds())
}

// CheckOrigin rejects state-changing requests whose Origin is missing, "null"
// or not in the configured origin allowlist.
func CheckOrigin(allowed func(string) bool) gin.HandlerFunc {
	require := RequireOrigin(allowed)
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead {
			c.Next()
			return
		}
		require(c)
	}
}

// RequireOrigin checks the Origin of every request, GET included; the
// WebSocket handshake is a GET that browsers send cross-site.
func RequireOrigin(allowed func(string) bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !allowed(c.GetHeader("Origin")) {
			Abort(c, apperr.Err(apperr.ApiErrCodeInvalidOrigin, "请求来源无效"))
			return
		}
		c.Next()
	}
}

// Credential returns the identity cookie value, or "".
func Credential(r *http.Request) string {
	if c, err := r.Cookie(CookieName); err == nil {
		return c.Value
	}
	return ""
}

const userKey = "file_fire.user"

// RequireUser resolves the operator from the identity cookie only.
func RequireUser(identify func(ctx context.Context, credential string) (dto.User, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		u, err := identify(c.Request.Context(), Credential(c.Request))
		if err != nil {
			Abort(c, err)
			return
		}
		c.Set(userKey, u)
		c.Next()
	}
}

// UserOf returns the user set by RequireUser.
func UserOf(c *gin.Context) (dto.User, error) {
	value, exists := c.Get(userKey)
	user, valid := value.(dto.User)
	if !exists || !valid || user.UserID == "" {
		return dto.User{}, apperr.Err(apperr.ApiErrCodeUnauthenticated, "身份无效或已失效")
	}
	return user, nil
}

// Abort writes the error response and stops the handler chain.
func Abort(c *gin.Context, err error) {
	c.AbortWithStatusJSON(http.StatusOK, dto.Fail(apperr.ForClient(err)))
}
