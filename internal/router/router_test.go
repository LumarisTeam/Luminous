package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"luminous/internal/config"
	"luminous/internal/handler"
	"luminous/internal/mcpserver"
	"luminous/internal/middleware"

	"github.com/gin-gonic/gin"
)

func testRouter(t *testing.T) http.Handler {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Cleanup(middleware.StopRateLimiter)
	r, err := SetupRouter(handler.NewSchoolHandler(nil), handler.NewAdminHandler(nil, nil), handler.NewAppHandler(config.ReleaseConfig{}),
		"admin", "", 100, 100, "", mcpserver.NewHandler(nil, nil, config.ReleaseConfig{}))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func postMCP(r http.Handler, path, authorization, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

const listTools = `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`

func TestMCPAuthorizationThroughRouter(t *testing.T) {
	r := testRouter(t)
	tests := []struct {
		name, path, authorization string
		want                      int
	}{
		{"anonymous", "/mcp", "", 200},
		{"trailing slash", "/mcp/", "", 200},
		{"legacy global token", "/mcp", "Bearer old-global-token", 200},
		{"calendar key", "/mcp", "Bearer lum_cal_a", 401},
		{"malformed personal key", "/mcp", "bearer lum_mcp_a", 401},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := postMCP(r, tt.path, tt.authorization, listTools)
			if w.Code != tt.want {
				t.Fatalf("got %d %s, want %d", w.Code, w.Body, tt.want)
			}
			if tt.want == 200 && !strings.Contains(w.Body.String(), "list_schools") {
				t.Errorf("public tools missing in %s", w.Body)
			}
			if got := w.Header().Get("WWW-Authenticate"); (got == "Bearer") != (tt.want == 401) {
				t.Errorf("WWW-Authenticate = %q", got)
			}
		})
	}
}

func TestMCPRejectsOversizedBody(t *testing.T) {
	r := testRouter(t)
	if w := postMCP(r, "/mcp", "", listTools+strings.Repeat(" ", 1<<20)); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

func TestMCPPreflightAllowsProtocolHeaders(t *testing.T) {
	r := testRouter(t)
	req := httptest.NewRequest(http.MethodOptions, "/mcp", nil)
	req.Header.Set("Origin", "https://app.example.com")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers", "authorization,content-type,mcp-protocol-version")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("got %d", w.Code)
	}
	allowed := map[string]bool{}
	for _, name := range strings.Split(w.Header().Get("Access-Control-Allow-Headers"), ",") {
		allowed[strings.ToLower(strings.TrimSpace(name))] = true
	}
	for _, name := range []string{"content-type", "authorization", "mcp-protocol-version", "mcp-session-id", "mcp-method", "mcp-name", "last-event-id"} {
		if !allowed[name] {
			t.Errorf("preflight does not allow %s", name)
		}
	}
}

func TestServiceTokenRoutesRequireAdmin(t *testing.T) {
	r := testRouter(t)
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/admin/schools/XAUAT/service-token", nil))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s: got %d, want 401", method, w.Code)
		}
	}
}
