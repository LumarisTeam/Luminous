package mcpserver

import (
	"luminous/internal/config"
	"luminous/internal/model"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublicToolsExcludePersonalAndLegacyCookieTools(t *testing.T) {
	handler := NewHandler(nil, nil, config.ReleaseConfig{})
	for _, token := range []string{"", "old-global-token"} {
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("unexpected response %d %s", w.Code, w.Body)
		}
		for _, private := range []string{"get_course", "get_exam_arrangements", "get_scores", "cookie", "student_id"} {
			if strings.Contains(w.Body.String(), private) {
				t.Fatalf("public tools exposed %s", private)
			}
		}
	}
}
func TestPersonalKeyFailsClosedWhenAuthorizationUnconfigured(t *testing.T) {
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{}`))
	r.Header.Set("Authorization", "Bearer lum_mcp_XAUAT.id.secret")
	w := httptest.NewRecorder()
	repo := schoolRepo{schools: []*model.School{{Code: "XAUAT", Website: "https://eduapi.example", Enabled: true}}}
	NewHandler(repo, schoolTokens{}, config.ReleaseConfig{}).ServeHTTP(w, r)
	if w.Code != 503 {
		t.Fatalf("got %d", w.Code)
	}
}

func TestMcpKeyScopesAndSeparateDownstreamGrant(t *testing.T) {
	const service = "01234567890123456789012345678901"
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Luminous-Service") != service {
			t.Error("missing service credential")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/internal/mcp/introspect":
			w.Write([]byte(`{"scopes":["exams:read"],"grant":"lum_grant_separate"}`))
		case "/v1/internal/me/exams":
			if r.Header.Get("Authorization") != "Bearer lum_grant_separate" {
				t.Error("user key was forwarded downstream")
			}
			w.Write([]byte(`{"syncedAt":"2026-12-26T00:00:00Z","data":[]}`))
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	handler := newHandler(schoolRepo{schools: []*model.School{{Code: "XAUAT", Website: upstream.URL, Enabled: true}}}, schoolTokens{"XAUAT": service}, config.ReleaseConfig{}, upstream.Client(), requestBudget)
	call := func(body string) string {
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer lum_mcp_XAUAT.id.secret")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("unexpected status %d %s", w.Code, w.Body)
		}
		return w.Body.String()
	}
	tools := call(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	if !strings.Contains(tools, "get_exam_arrangements") || strings.Contains(tools, "get_course") || strings.Contains(tools, "student_id") {
		t.Fatalf("wrong scoped tools %s", tools)
	}
	data := call(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_exam_arrangements","arguments":{}}}`)
	if !strings.Contains(data, "syncedAt") {
		t.Fatalf("missing synced data %s", data)
	}
	injected := call(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_exam_arrangements","arguments":{"student_id":"other"}}}`)
	if !strings.Contains(injected, `"isError":true`) {
		t.Fatalf("identity injection allowed %s", injected)
	}
}
