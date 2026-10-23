// Package route wires URLs to the handler structs and middleware on gin.
package route

import (
	"io/fs"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	apperr "file_fire/internal/errors"
	"file_fire/internal/handler"
	"file_fire/internal/middleware"
	"file_fire/internal/service"
	"file_fire/internal/websocket"
)

func init() { gin.SetMode(gin.ReleaseMode) }

// NewRouter wires HTTP routes. web is the embedded frontend (nil in API-only
// builds, where page requests are 404). gin requires one param name per path
// segment, so every room route shares :id for the room.
func NewRouter(hub *websocket.Hub, svc *service.Services, web fs.FS) http.Handler {
	cfg := hub.Config()
	healthHandler := handler.NewHealthHandler(hub)
	identityHandler := handler.NewIdentityHandler(svc.Identity, cfg)
	roomHandler := handler.NewRoomHandler(svc.Room)
	messageHandler := handler.NewMessageHandler(svc.Message)
	uploadHandler := handler.NewUploadHandler(svc.Upload)
	attachmentHandler := handler.NewAttachmentHandler(svc.Attachment)

	r := gin.New()
	r.RedirectTrailingSlash = false
	r.HandleMethodNotAllowed = true
	r.GET("/healthz", healthHandler.Check)
	r.HEAD("/healthz", healthHandler.Check)
	r.GET("/ws", middleware.NoStore, middleware.RequireOrigin(cfg.AllowsOrigin), middleware.RequireUser(svc.Identity.Identify), websocket.Handler(hub))

	api := r.Group("/api", middleware.NoStore, middleware.CheckOrigin(cfg.AllowsOrigin))
	api.POST("/identity", identityHandler.Ensure)
	authed := api.Group("", middleware.RequireUser(svc.Identity.Identify))
	authed.GET("/room", roomHandler.List)
	roomApi := authed.Group("/room/:id")
	roomApi.POST("/invite", roomHandler.CreateInvite)
	roomApi.GET("/message", messageHandler.History)
	roomApi.GET("/search", messageHandler.Search)
	roomApi.POST("/upload", uploadHandler.CreateBatch)
	roomApi.GET("/upload/:batch_id", uploadHandler.GetBatch)
	roomApi.POST("/upload/:batch_id/complete", uploadHandler.CompleteBatch)
	roomApi.PUT("/upload/:batch_id/items/:upload_id", uploadHandler.PutItem)
	for _, m := range []string{http.MethodGet, http.MethodHead} {
		roomApi.Handle(m, "/attachment/:attachment_id/download", attachmentHandler.Download)
		roomApi.Handle(m, "/attachment/:attachment_id/preview", attachmentHandler.Preview)
	}

	// Fallbacks run without group middleware, so API errors set no-store here.
	var static http.Handler
	if web != nil {
		static = middleware.LocalPages(handler.NewStaticHandler(web), cfg)
	}
	r.NoRoute(func(c *gin.Context) {
		switch {
		case isAPI(c.Request.URL.Path):
			c.Header("Cache-Control", "no-store")
			middleware.Abort(c, apperr.Err(apperr.ApiErrCodeNotFound, "接口不存在"))
		case static != nil:
			static.ServeHTTP(c.Writer, c.Request)
		default:
			c.Status(http.StatusNotFound)
		}
	})
	r.NoMethod(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		middleware.Abort(c, apperr.ErrInvalid("方法不允许"))
	})
	return r
}

func isAPI(p string) bool { return p == "/api" || strings.HasPrefix(p, "/api/") }
