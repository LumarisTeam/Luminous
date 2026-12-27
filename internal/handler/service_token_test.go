package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"luminous/internal/model"
	"luminous/internal/repository"

	"github.com/gin-gonic/gin"
)

type fakeTokens struct {
	stored map[string]string
	err    error
}

func (f *fakeTokens) FindServiceToken(_ context.Context, code string) (*model.ServiceToken, error) {
	if f.stored[code] == "" {
		return nil, repository.ErrTokenNotFound
	}
	return &model.ServiceToken{Token: f.stored[code], UpdatedAt: time.Now()}, nil
}

func (f *fakeTokens) SetServiceToken(_ context.Context, code, token string) (*model.ServiceToken, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.stored[code] = token
	return &model.ServiceToken{Token: token, UpdatedAt: time.Now()}, nil
}

func (f *fakeTokens) DeleteServiceToken(_ context.Context, code string) error {
	if f.stored[code] == "" {
		return repository.ErrTokenNotFound
	}
	delete(f.stored, code)
	return nil
}

func serveToken(tokens *fakeTokens, method, code, body string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	h := NewAdminHandler(nil, tokens)
	r := gin.New()
	r.GET("/:code", h.GetServiceToken)
	r.PUT("/:code", h.SetServiceToken)
	r.DELETE("/:code", h.DeleteServiceToken)
	req := httptest.NewRequest(method, "/"+code, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestServiceTokenIsStoredButNeverReturned(t *testing.T) {
	tokens := &fakeTokens{stored: map[string]string{}}
	secret := strings.Repeat("s", 32)
	steps := []struct {
		method, body string
		want         int
	}{
		{"GET", "", 404},
		{"PUT", `{"token":"` + secret + `"}`, 200},
		{"GET", "", 200},
		{"DELETE", "", 200},
		{"DELETE", "", 404},
	}
	for i, step := range steps {
		w := serveToken(tokens, step.method, "XAUAT", step.body)
		if w.Code != step.want {
			t.Fatalf("step %d: got %d %s, want %d", i, w.Code, w.Body, step.want)
		}
		if strings.Contains(w.Body.String(), secret) {
			t.Fatalf("step %d returned the token", i)
		}
		if step.method != "DELETE" && step.want == 200 && !strings.Contains(w.Body.String(), "updated_at") {
			t.Errorf("step %d: missing updated_at in %s", i, w.Body)
		}
		if step.method == "PUT" && tokens.stored["XAUAT"] != secret {
			t.Fatal("token was not stored")
		}
	}
}

func TestSetServiceTokenRejectsUnusableInput(t *testing.T) {
	valid := `{"token":"` + strings.Repeat("s", 32) + `"}`
	tests := []struct {
		name, code, body string
		err              error
		want             int
	}{
		{"short", "XAUAT", `{"token":"` + strings.Repeat("s", 31) + `"}`, nil, 400},
		{"long", "XAUAT", `{"token":"` + strings.Repeat("s", 257) + `"}`, nil, 400},
		{"space", "XAUAT", `{"token":"` + strings.Repeat("s", 32) + ` "}`, nil, 400},
		{"line break", "XAUAT", `{"token":"` + strings.Repeat("s", 32) + `\n"}`, nil, 400},
		{"not ASCII", "XAUAT", `{"token":"` + strings.Repeat("密", 32) + `"}`, nil, 400},
		{"missing", "XAUAT", `{}`, nil, 400},
		{"bad code", "xauat", valid, nil, 400},
		{"unknown school", "NOPE", valid, repository.ErrNotFound, 404},
		{"used by another school", "XAUAT", valid, repository.ErrTokenInUse, 409},
		{"database down", "XAUAT", valid, errors.New("connection refused"), http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tokens := &fakeTokens{stored: map[string]string{}, err: tt.err}
			if w := serveToken(tokens, "PUT", tt.code, tt.body); w.Code != tt.want {
				t.Fatalf("got %d %s, want %d", w.Code, w.Body, tt.want)
			}
			if len(tokens.stored) != 0 {
				t.Error("rejected token was stored")
			}
		})
	}
}
