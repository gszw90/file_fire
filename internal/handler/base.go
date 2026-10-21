package handler

import (
	"errors"
	"net/http"

	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/middleware"

	"github.com/gin-gonic/gin"
)

const maxJSONBody = 256 << 10

// bindRequest fills req with gin's binders: route params (`uri`), then a
// JSON body of at most 256 KiB when withJSON, then the query (`form`).
// Path fields are tagged json:"-", so a body can never replace them. Any
// failure is answered as invalid_request and false is returned.
func bindRequest(c *gin.Context, req any, withJSON bool) bool {
	if err := c.ShouldBindUri(req); err != nil {
		fail(c, apperr.ErrInvalid("参数无效"))
		return false
	}
	if withJSON {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxJSONBody)
		if err := c.ShouldBindJSON(req); err != nil {
			if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
				fail(c, apperr.ErrInvalid("请求体过大"))
			} else {
				fail(c, apperr.ErrInvalid("请求体无效"))
			}
			return false
		}
	}
	if err := c.ShouldBindQuery(req); err != nil {
		fail(c, apperr.ErrInvalid("参数无效"))
		return false
	}
	return true
}

// ok answers 200 {code: 0, message: "success", data}.
func ok(c *gin.Context, data any) {
	c.JSON(http.StatusOK, dto.OK(data))
}

// fail answers 200 {code, message, data: {retryable, retry_at}} and stops the chain.
func fail(c *gin.Context, err error) { middleware.Abort(c, err) }
