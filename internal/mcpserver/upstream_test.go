package mcpserver

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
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
	testKey     = "lum_key_XAUAT.id.user-secret"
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
	return newHandler(schoolRepo{schools: []*model.School{{Code: "XAUAT", Website: server.URL + "/v1", Enabled: true}}},
		schoolTokens{"XAUAT": testService}, config.ReleaseConfig{}, client, budget)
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
		{"Bearer lum_key_XAUAT.a.b", 200, 1},
		{"bearer lum_key_XAUAT.a.b", 200, 1},
		{"BEARER   lum_key_XAUAT.a.b  ", 200, 1},
		{"Bearer\tlum_key_XAUAT.a.b", 200, 1},
		{"Bearer lum_mcp_XAUAT.a.b", 401, 0},
		{"Bearer lum_cal_a", 401, 0},
		{"Bearer lum_key_a.b", 401, 0},
		{"Bearer lum_key_xauat.a.b", 401, 0},
		{"Bearer lum_key_XAUAT.a", 401, 0},
		{"Bearer lum_key_XAUAT..b", 401, 0},
		{"Bearer lum_key_XAUAT.a.b.c", 401, 0},
		{"Bearer lum_key_.a.b", 401, 0},
		{"Bearer lum_session_a", 401, 0},
		{"Bearer Bearer lum_key_XAUAT.a.b", 401, 0},
		{"Basic lum_key_XAUAT.a.b", 401, 0},
		{"lum_key_XAUAT.a.b", 401, 0},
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
				if body.Token != "lum_key_XAUAT.a.b" {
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
	err     error
}

func (r schoolRepo) FindEnabled(context.Context) ([]*model.School, error) { return r.schools, nil }

func (r schoolRepo) FindByCode(_ context.Context, code string) (*model.School, error) {
	if r.err != nil {
		return nil, r.err
	}
	for _, s := range r.schools {
		if s.Code == code {
			return s, nil
		}
	}
	return nil, repository.ErrNotFound
}

type schoolTokens map[string]string

func (s schoolTokens) FindServiceToken(_ context.Context, code string) (*model.ServiceToken, error) {
	if s[code] == "" {
		return nil, repository.ErrTokenNotFound
	}
	return &model.ServiceToken{Token: s[code]}, nil
}

func (schoolTokens) SetServiceToken(context.Context, string, string) (*model.ServiceToken, error) {
	panic("not used by the MCP server")
}

func (schoolTokens) DeleteServiceToken(context.Context, string) error {
	panic("not used by the MCP server")
}

// Each key, and each service credential, must reach only its own school.
func TestKeysAreRoutedToTheirOwnSchool(t *testing.T) {
	tokens := schoolTokens{"XAUAT": strings.Repeat("x", 32), "NW-PU_1": strings.Repeat("n", 32)}
	var schools []*model.School
	pool := x509.NewCertPool()
	hits := map[string]*atomic.Int32{}
	// Production registers websites both with and without /v1.
	for code, suffix := range map[string]string{"XAUAT": "/v1", "NW-PU_1": ""} {
		hits[code] = &atomic.Int32{}
		grant := "lum_grant_" + code
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits[code].Add(1)
			if r.Header.Get("X-Luminous-Service") != tokens[code] {
				t.Errorf("%s received the credential of another school", code)
			}
			switch r.URL.Path {
			case "/v1/internal/mcp/introspect":
				var body struct{ Token string }
				json.NewDecoder(r.Body).Decode(&body)
				if body.Token != "lum_key_"+code+".id.secret" {
					t.Errorf("%s received the key %q", code, body.Token)
				}
				io.WriteString(w, `{"scopes":["exams:read"],"grant":"`+grant+`"}`)
			case "/v1/internal/me/exams":
				if r.Header.Get("Authorization") != "Bearer "+grant {
					t.Errorf("%s received a wrong grant", code)
				}
				io.WriteString(w, `{"syncedAt":"2026-12-26T00:00:00Z","data":["`+code+`"]}`)
			default:
				t.Errorf("unexpected path %s", r.URL.Path)
			}
		}))
		t.Cleanup(server.Close)
		pool.AddCert(server.Certificate())
		schools = append(schools, &model.School{Code: code, Website: server.URL + suffix, Enabled: true})
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	handler := newHandler(schoolRepo{schools: schools}, tokens, config.ReleaseConfig{}, client, requestBudget)
	for code := range tokens {
		for _, count := range hits {
			count.Store(0)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, mcpRequest(callExams, "Bearer lum_key_"+code+".id.secret"))
		if w.Code != 200 || !strings.Contains(w.Body.String(), code) {
			t.Fatalf("%s: got %d %s", code, w.Code, w.Body)
		}
		for other, count := range hits {
			if want := map[bool]int32{true: 2, false: 0}[other == code]; count.Load() != want {
				t.Errorf("key of %s: %s got %d requests, want %d", code, other, count.Load(), want)
			}
		}
	}
}

func TestKeysOfUnusableSchoolsAreRejectedWithoutAnUpstreamCall(t *testing.T) {
	school := func(website string, enabled bool) schoolRepo {
		return schoolRepo{schools: []*model.School{{Code: "XAUAT", Website: website, Enabled: enabled}}}
	}
	configured := schoolTokens{"XAUAT": testService}
	tests := []struct {
		name    string
		repo    schoolRepo
		tokens  schoolTokens
		want    int
		wantLog string
	}{
		{"unknown", schoolRepo{}, configured, 401, ""},
		{"disabled", school("https://eduapi.example", false), configured, 503, "disabled"},
		{"no token", school("https://eduapi.example", true), schoolTokens{"NWPU": testService}, 503, "no service token"},
		{"not https", school("http://eduapi.example/v1", true), configured, 503, "https"},
		{"no website", school("", true), configured, 503, "https"},
		{"database down", schoolRepo{err: errors.New("connection refused")}, configured, 503, "connection refused"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				t.Errorf("unexpected request to %s", r.URL)
				return nil, errors.New("blocked")
			})}
			w := httptest.NewRecorder()
			newHandler(tt.repo, tt.tokens, config.ReleaseConfig{}, client, requestBudget).ServeHTTP(w, mcpRequest(listTools, "Bearer "+testKey))
			if w.Code != tt.want {
				t.Fatalf("got %d %s, want %d", w.Code, w.Body, tt.want)
			}
			if !strings.Contains(logs.String(), tt.wantLog) || (tt.wantLog == "" && logs.Len() > 0) {
				t.Errorf("log %q, want %q", logs, tt.wantLog)
			}
			assertNoSecrets(t, logs.String()+w.Body.String())
		})
	}
}

func TestToolsFollowTheScopesOfTheKey(t *testing.T) {
	tests := map[string]string{
		"courses:read": "get_course", "exams:read": "get_exam_arrangements", "scores:read": "get_scores",
		"progress:read": "get_study_progress", "program:read": "get_training_program",
		"exams.seat:read": "", "calendar:read": "", "future:read": "",
	}
	for scope, tool := range tests {
		t.Run(scope, func(t *testing.T) {
			resource, _, _ := strings.Cut(scope, ":")
			handler := upstreamHandler(t, requestBudget, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/internal/mcp/introspect":
					io.WriteString(w, `{"scopes":["`+scope+`"],"grant":"`+testGrant+`"}`)
				case "/v1/internal/me/" + resource:
					io.WriteString(w, `{"syncedAt":"2026-12-26T00:00:00Z","data":["`+resource+`"]}`)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			})
			call := func(body string) string {
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, mcpRequest(body, "Bearer "+testKey))
				if w.Code != 200 {
					t.Fatalf("got %d %s", w.Code, w.Body)
				}
				return w.Body.String()
			}
			list := call(listTools)
			for _, other := range tests {
				if other != "" && strings.Contains(list, `"`+other+`"`) != (other == tool) {
					t.Errorf("wrong visibility of %s in %s", other, list)
				}
			}
			if tool == "" {
				return
			}
			data := call(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":{}}}`)
			if !strings.Contains(data, "syncedAt") || strings.Contains(data, `"isError":true`) {
				t.Errorf("unexpected data %s", data)
			}
		})
	}
}

// A token stored while the server runs applies to the next request.
func TestServiceTokenChangesApplyWithoutRestart(t *testing.T) {
	captureLogs(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Luminous-Service") != testService {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"error":"service_unauthorized"}`)
			return
		}
		io.WriteString(w, validAuth)
	}))
	defer server.Close()
	tokens := schoolTokens{}
	repo := schoolRepo{schools: []*model.School{{Code: "XAUAT", Website: server.URL, Enabled: true}}}
	handler := newHandler(repo, tokens, config.ReleaseConfig{}, server.Client(), requestBudget)
	for i, step := range []struct {
		token string
		want  int
	}{{"", 503}, {strings.Repeat("o", 32), 503}, {testService, 200}, {"", 503}} {
		tokens["XAUAT"] = step.token
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, mcpRequest(listTools, "Bearer "+testKey))
		if w.Code != step.want {
			t.Fatalf("step %d: got %d %s, want %d", i, w.Code, w.Body, step.want)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestListSchoolsReturnsAnObject(t *testing.T) {
	for name, schools := range map[string][]*model.School{"schools": {{Code: "XAUAT"}}, "empty": nil} {
		t.Run(name, func(t *testing.T) {
			handler := NewHandler(schoolRepo{schools: schools}, nil, config.ReleaseConfig{})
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
