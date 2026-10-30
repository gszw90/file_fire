package middleware_test

import (
	"context"
	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/handler"
	"file_fire/internal/middleware"
	"file_fire/internal/websocket"
	"github.com/gin-gonic/gin"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"file_fire/internal/testsrv"

	ws "github.com/coder/websocket"
)

func TestMiddlewareOriginAndIdentity(t *testing.T) {
	e := testsrv.Start(t, nil)
	a := e.NewClient()

	cases := []struct {
		name, origin string
	}{{"missing", ""}, {"null", "null"}, {"foreign", "https://evil.example"}, {"other port", strings.Replace(e.URL, "127.0.0.1", "localhost", 1)}}
	for _, c := range cases {
		req, _ := http.NewRequest("POST", e.URL+"/api/room/x/invite", strings.NewReader("{}"))
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		resp, err := a.HTTP.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		code, _ := testsrv.Decode(resp, nil)
		resp.Body.Close()
		if resp.StatusCode != 200 || code != int(apperr.ApiErrCodeInvalidOrigin) || resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s origin: status %d code %d cache %q", c.name, resp.StatusCode, code, resp.Header.Get("Cache-Control"))
		}
	}

	// Reads still require the cookie; no identity → 401, never a silent new user.
	resp, _ := http.Get(e.URL + "/api/room")
	if code, _ := testsrv.Decode(resp, nil); code != int(apperr.ApiErrCodeUnauthenticated) {
		t.Fatalf("anonymous read: %d", code)
	}
	// A forged cookie is not an identity.
	req, _ := http.NewRequest("GET", e.URL+"/api/room", nil)
	req.AddCookie(&http.Cookie{Name: "file_fire_identity", Value: "forged"})
	resp, _ = http.DefaultClient.Do(req)
	if code, _ := testsrv.Decode(resp, nil); code != int(apperr.ApiErrCodeUnauthenticated) {
		t.Fatalf("forged cookie: %d", code)
	}

	// Oversized JSON bodies are rejected.
	big := strings.NewReader(`{"submission_id":"` + strings.Repeat("a", 300<<10) + `"}`)
	if st := a.Do("POST", "/api/room/x/upload", big, nil); st != int(apperr.ApiErrCodeInvalidRequest) {
		t.Fatalf("oversized body: %d", st)
	}

	// WebSocket handshake enforces Origin and identity too.
	for _, hdr := range []http.Header{{"Origin": {"https://evil.example"}}, {"Origin": {e.URL}}} {
		_, resp, err := ws.Dial(context.Background(), "ws"+strings.TrimPrefix(e.URL, "http")+"/ws", &ws.DialOptions{HTTPHeader: hdr})
		if err == nil || resp == nil || resp.StatusCode == http.StatusSwitchingProtocols {
			t.Fatalf("ws handshake must be rejected: %v", resp)
		}
	}

	// Unknown API routes are JSON not_found with no-store; health is public.
	r := a.Raw("GET", "/api/nope", nil, nil)
	if code, _ := testsrv.Decode(r, nil); code != int(apperr.ApiErrCodeNotFound) || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("api 404: %d %q", code, r.Header.Get("Cache-Control"))
	}
	if code := a.Do("GET", "/healthz", nil, nil); code != 0 {
		t.Fatalf("healthz %d", code)
	}
	if r := a.Raw("GET", "/", nil, nil); r.StatusCode != 404 {
		t.Fatalf("API-only build must 404 pages, got %d", r.StatusCode)
	}
}

func TestUserOf(t *testing.T) {
	cases := []struct {
		name    string
		value   any
		present bool
		wantID  string
	}{
		{name: "missing"},
		{name: "wrong type", value: "user", present: true},
		{name: "nil", present: true},
		{name: "empty user", value: dto.User{}, present: true},
		{name: "valid user", value: dto.User{UserID: "user-1"}, present: true, wantID: "user-1"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			if testCase.present {
				ctx.Set("file_fire.user", testCase.value)
			}
			user, err := middleware.UserOf(ctx)
			if testCase.wantID == "" {
				if err == nil || apperr.AsAPIError(err).Code != apperr.ApiErrCodeUnauthenticated || user.UserID != "" {
					t.Fatalf("invalid identity: user=%+v err=%v", user, err)
				}
				return
			}
			if err != nil || user.UserID != testCase.wantID {
				t.Fatalf("valid identity: user=%+v err=%v", user, err)
			}
		})
	}
}

func TestHandlersRejectMissingUser(t *testing.T) {
	var hub *websocket.Hub
	for name, handle := range map[string]gin.HandlerFunc{
		"HTTP":      handler.NewRoomHandler(nil).List,
		"WebSocket": hub.Handler,
	} {
		t.Run(name, func(t *testing.T) {
			router := gin.New()
			router.GET("/", handle)
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
			response := recorder.Result()
			defer response.Body.Close()
			code, err := testsrv.Decode(response, nil)
			if response.StatusCode != http.StatusOK || code != int(apperr.ApiErrCodeUnauthenticated) {
				t.Fatalf("missing identity: status=%d code=%d err=%v", response.StatusCode, code, err)
			}
		})
	}
}
