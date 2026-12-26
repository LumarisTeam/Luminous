package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"luminous/internal/config"
	"luminous/internal/model"
	"luminous/internal/repository"
)

const (
	testService = "01234567890123456789012345678901"
	testKey     = "lum_mcp_user-secret"
	testGrant   = "lum_grant_secret"
	listTools   = `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
	callExams   = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_exam_arrangements","arguments":{}}}`
	validAuth   = `{"scopes":["exams:read"],"grant":"` + testGrant + `"}`
)

func mcpRequest(body, authorization string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	if authorization != "" {
		r.Header.Set("Authorization", authorization)
	}
	return r
}

func upstreamHandler(t *testing.T, budget time.Duration, upstream http.HandlerFunc) http.Handler {
	t.Helper()
	server := httptest.NewTLSServer(upstream)
	t.Cleanup(server.Close)
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return newHandler(nil, config.ReleaseConfig{}, config.EduAPIConfig{URL: server.URL, InternalToken: testService}, client, budget)
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logs
}

func assertNoSecrets(t *testing.T, text string) {
	t.Helper()
	for _, secret := range []string{testKey, testGrant, testService} {
		if strings.Contains(text, secret) {
			t.Errorf("secret %q leaked in %s", secret, text)
		}
	}
}

func TestIntrospectionFailuresAreNotReportedAsInvalidKeys(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		header     http.Header
		want       int
		challenge  string
		retryAfter string
		wantLog    string
	}{
		{name: "invalid key", status: 401, body: `{"error":"invalid_key"}`, want: 401, challenge: "Bearer"},
		{name: "rate limited", status: 429, header: http.Header{"Retry-After": {"17"}}, want: 429, retryAfter: "17", wantLog: "status=429"},
		{name: "service credential", status: 403, body: `{"error":"service_unauthorized"}`, want: 503, wantLog: "LUMINOUS_INTERNAL_TOKEN"},
		{name: "server error", status: 500, want: 503, wantLog: "status=500"},
		{name: "restarting", status: 503, header: http.Header{"Retry-After": {"5"}}, want: 503, wantLog: "status=503"},
		{name: "redirect", status: 302, header: http.Header{"Location": {"/login"}}, want: 503, wantLog: "status=302"},
		{name: "bad JSON", status: 200, body: `<html>`, want: 503, wantLog: "invalid JSON"},
		{name: "no grant", status: 200, body: `{}`, want: 503, wantLog: "no grant"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			handler := upstreamHandler(t, requestBudget, func(w http.ResponseWriter, r *http.Request) {
				for name, values := range tt.header {
					w.Header()[name] = values
				}
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
			})
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, mcpRequest(listTools, "Bearer "+testKey))
			if w.Code != tt.want {
				t.Fatalf("got %d %s, want %d", w.Code, w.Body, tt.want)
			}
			if got := w.Header().Get("WWW-Authenticate"); got != tt.challenge {
				t.Errorf("WWW-Authenticate = %q, want %q", got, tt.challenge)
			}
			if got := w.Header().Get("Retry-After"); got != tt.retryAfter {
				t.Errorf("Retry-After = %q, want %q", got, tt.retryAfter)
			}
			if !strings.Contains(logs.String(), tt.wantLog) || (tt.wantLog == "" && logs.Len() > 0) {
				t.Errorf("log %q, want %q", logs, tt.wantLog)
			}
			assertNoSecrets(t, logs.String()+w.Body.String())
		})
	}
}

func TestAuthorizationHeaderForms(t *testing.T) {
	tests := []struct {
		header         string
		status         int
		introspections int32
	}{
		{"Bearer lum_mcp_a", 200, 1},
		{"bearer lum_mcp_a", 200, 1},
		{"BEARER   lum_mcp_a  ", 200, 1},
		{"Bearer\tlum_mcp_a", 200, 1},
		{"Bearer lum_cal_a", 401, 0},
		{"Bearer lum_session_a", 401, 0},
		{"Bearer Bearer lum_mcp_a", 401, 0},
		{"Basic lum_mcp_a", 401, 0},
		{"lum_mcp_a", 401, 0},
		{"Bearer old-global-token", 200, 0},
		{"Bearer", 200, 0},
		{"", 200, 0},
	}
	for _, tt := range tests {
		t.Run(tt.header, func(t *testing.T) {
			var introspections atomic.Int32
			handler := upstreamHandler(t, requestBudget, func(w http.ResponseWriter, r *http.Request) {
				introspections.Add(1)
				var body struct{ Token string }
				json.NewDecoder(r.Body).Decode(&body)
				if body.Token != "lum_mcp_a" {
					t.Errorf("introspected token %q", body.Token)
				}
				io.WriteString(w, validAuth)
			})
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, mcpRequest(listTools, tt.header))
			if w.Code != tt.status || introspections.Load() != tt.introspections {
				t.Fatalf("got %d with %d introspections, want %d with %d", w.Code, introspections.Load(), tt.status, tt.introspections)
			}
			if tt.status == 401 && w.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Error("missing WWW-Authenticate")
			}
			if personal := strings.Contains(w.Body.String(), "get_exam_arrangements"); personal != (tt.introspections == 1) {
				t.Errorf("personal tools listed: %v", personal)
			}
		})
	}
}

func TestDataFailuresAreExplainedInTheToolResult(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		want    string
		wantLog string
	}{
		{"revoked", 401, `{"error":"invalid_grant"}`, "授权已失效", ""},
		{"scope", 403, `{"error":"insufficient_scope"}`, "没有读取该数据的权限", ""},
		{"service credential", 403, `{"error":"service_unauthorized"}`, "暂时不可用", "LUMINOUS_INTERNAL_TOKEN"},
		{"not synced", 409, `{"error":"sync_required"}`, "更新共享数据", ""},
		{"rate limited", 429, ``, "请求过于频繁", "status=429"},
		{"server error", 500, ``, "暂时不可用", "status=500"},
		{"bad JSON", 200, `[`, "暂时不可用", "invalid JSON"},
		{"not an object", 200, `null`, "暂时不可用", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			handler := upstreamHandler(t, requestBudget, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/internal/mcp/introspect" {
					io.WriteString(w, validAuth)
					return
				}
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
			})
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, mcpRequest(callExams, "Bearer "+testKey))
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"isError":true`) || !strings.Contains(w.Body.String(), tt.want) {
				t.Fatalf("got %d %s, want %q", w.Code, w.Body, tt.want)
			}
			if !strings.Contains(logs.String(), tt.wantLog) || (tt.wantLog == "" && logs.Len() > 0) {
				t.Errorf("log %q, want %q", logs, tt.wantLog)
			}
			assertNoSecrets(t, logs.String()+w.Body.String())
		})
	}
}

// Both calls share one deadline, and the answer still arrives before the server
// gives up writing. Each delay alone fits the budget, together they do not.
func TestOneDeadlineCoversAllUpstreamCalls(t *testing.T) {
	const budget = 600 * time.Millisecond
	wait := func(r *http.Request, d time.Duration) {
		io.Copy(io.Discard, r.Body) // lets the server notice a dropped connection
		select {
		case <-time.After(d):
		case <-r.Context().Done():
		}
	}
	serve := func(t *testing.T, introspectDelay, dataDelay time.Duration) (int, string, time.Duration) {
		captureLogs(t)
		server := httptest.NewUnstartedServer(upstreamHandler(t, budget, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/internal/mcp/introspect" {
				wait(r, introspectDelay)
				io.WriteString(w, validAuth)
				return
			}
			wait(r, dataDelay)
			io.WriteString(w, `{"syncedAt":"2026-12-26T00:00:00Z","data":[]}`)
		}))
		server.Config.WriteTimeout = 3 * time.Second
		server.Start()
		defer server.Close()
		req, _ := http.NewRequest(http.MethodPost, server.URL+"/mcp", strings.NewReader(callExams))
		req.Header = mcpRequest("", "Bearer "+testKey).Header
		started := time.Now()
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatalf("no response: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body), time.Since(started)
	}

	t.Run("slow introspection", func(t *testing.T) {
		status, body, elapsed := serve(t, 10*time.Second, 0)
		if status != 503 || elapsed > 2*time.Second {
			t.Fatalf("got %d %s after %s", status, body, elapsed)
		}
	})
	t.Run("combined", func(t *testing.T) {
		status, body, elapsed := serve(t, 400*time.Millisecond, 400*time.Millisecond)
		if status != 200 || !strings.Contains(body, "暂时不可用") || elapsed > 2*time.Second {
			t.Fatalf("got %d %q after %s", status, body, elapsed)
		}
	})
}

type schoolRepo struct {
	repository.SchoolRepository
	schools []*model.School
}

func (r schoolRepo) FindEnabled(context.Context) ([]*model.School, error) { return r.schools, nil }

func TestListSchoolsReturnsAnObject(t *testing.T) {
	for name, schools := range map[string][]*model.School{"schools": {{Code: "XAUAT"}}, "empty": nil} {
		t.Run(name, func(t *testing.T) {
			handler := NewHandler(schoolRepo{schools: schools}, config.ReleaseConfig{}, config.EduAPIConfig{})
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, mcpRequest(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_schools","arguments":{}}}`, ""))
			var response struct {
				Result struct {
					Content           []json.RawMessage `json:"content"`
					StructuredContent struct {
						Schools []model.School `json:"schools"`
					} `json:"structuredContent"`
				} `json:"result"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
				t.Fatalf("%v in %s", err, w.Body)
			}
			got := response.Result
			if got.StructuredContent.Schools == nil || len(got.StructuredContent.Schools) != len(schools) || len(got.Content) != 1 {
				t.Fatalf("unexpected result %s", w.Body)
			}
		})
	}
}
