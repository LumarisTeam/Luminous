package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"luminous/internal/model"
	"luminous/internal/repository"
)

// personalAPI reads user-authorized data from the EduApi of one school.
type personalAPI struct {
	school       string
	baseURL      string // ends in /v1
	serviceToken string
	client       *http.Client
}

type authorization struct {
	Scopes []string `json:"scopes"`
	Grant  string   `json:"grant"`
}

// upstreamError is a non-200 answer from EduApi.
type upstreamError struct {
	status     int
	code       string
	retryAfter string
}

func (e *upstreamError) Error() string { return fmt.Sprintf("EduApi returned HTTP %d", e.status) }

// personalKey is a personal MCP key: lum_mcp_<school code>.<id>.<secret>. The
// code only selects the EduApi that verifies the key; it proves nothing itself.
type personalKey struct{ token, school string }

// parsePersonalKey extracts a personal MCP key from an Authorization header. The
// key is empty for anonymous access, which includes legacy non-lum_ tokens. It
// reports false when the header carries a lum_ token that cannot be a personal
// MCP key, so that a misconfigured client gets an error instead of public tools.
func parsePersonalKey(header string) (personalKey, bool) {
	fields := strings.Fields(header)
	if len(fields) == 2 && strings.EqualFold(fields[0], "Bearer") {
		if rest, found := strings.CutPrefix(fields[1], "lum_mcp_"); found {
			parts := strings.Split(rest, ".")
			if len(parts) != 3 || !model.IsValidSchoolCode(parts[0]) || parts[1] == "" || parts[2] == "" {
				return personalKey{}, false
			}
			return personalKey{token: fields[1], school: parts[0]}, true
		}
	}
	for _, field := range fields {
		if strings.HasPrefix(field, "lum_") {
			return personalKey{}, false
		}
	}
	return personalKey{}, true
}

// newPersonalAPI finds the EduApi of a school. The credential of one school is
// never sent to another. An unknown school makes the key invalid; everything else
// is a deployment problem, which leaves the key itself valid.
func newPersonalAPI(ctx context.Context, repo repository.SchoolRepository, tokens repository.ServiceTokenRepository, client *http.Client, code string) (*personalAPI, error) {
	unavailable := func(reason string) error {
		slog.Error("Personal MCP keys are unavailable for this school", "school", code, "reason", reason)
		return errors.New(reason)
	}
	school, err := repo.FindByCode(ctx, code)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, &upstreamError{status: http.StatusUnauthorized}
	}
	if err != nil {
		return nil, unavailable("school lookup failed: " + err.Error())
	}
	if !school.Enabled {
		return nil, unavailable("school is disabled")
	}
	service, err := tokens.FindServiceToken(ctx, code)
	if errors.Is(err, repository.ErrTokenNotFound) {
		return nil, unavailable("no service token is stored for it")
	}
	if err != nil {
		return nil, unavailable("service token lookup failed: " + err.Error())
	}
	baseURL, err := base(school.Website)
	if err != nil || !strings.HasPrefix(baseURL, "https://") {
		return nil, unavailable("website is not an https URL")
	}
	return &personalAPI{school: code, baseURL: baseURL, serviceToken: service.Token, client: client}, nil
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

func writeAuthError(w http.ResponseWriter, err error) {
	var upstream *upstreamError
	if errors.As(err, &upstream) {
		switch upstream.status {
		case http.StatusUnauthorized:
			unauthorized(w)
			return
		case http.StatusTooManyRequests:
			if upstream.retryAfter != "" {
				w.Header().Set("Retry-After", upstream.retryAfter)
			}
			http.Error(w, "too many requests", http.StatusTooManyRequests)
			return
		}
	}
	http.Error(w, "authorization unavailable", http.StatusServiceUnavailable)
}

func (p *personalAPI) introspect(ctx context.Context, token string) (authorization, error) {
	var auth authorization
	payload, err := json.Marshal(map[string]string{"token": token})
	if err != nil {
		return auth, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/internal/mcp/introspect", strings.NewReader(string(payload)))
	if err != nil {
		return auth, err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := p.do(req, 65536, &auth); err != nil {
		return authorization{}, err
	}
	if auth.Grant == "" {
		slog.Error("EduApi introspection response has no grant", "school", p.school)
		return authorization{}, errors.New("introspection response has no grant")
	}
	return auth, nil
}

func (p *personalAPI) read(ctx context.Context, resource, grant string) (map[string]any, error) {
	unavailable := errors.New("数据服务暂时不可用，请稍后重试")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/internal/me/"+resource, nil)
	if err != nil {
		return nil, unavailable
	}
	req.Header.Set("Authorization", "Bearer "+grant)
	var data map[string]any
	err = p.do(req, 1<<20, &data)
	if err == nil && data != nil {
		return data, nil
	}
	var upstream *upstreamError
	if errors.As(err, &upstream) {
		switch {
		case upstream.status == http.StatusUnauthorized:
			return nil, errors.New("授权已失效，请在光序检查密钥状态")
		case upstream.status == http.StatusForbidden && upstream.code == "insufficient_scope":
			return nil, errors.New("此密钥没有读取该数据的权限")
		case upstream.status == http.StatusConflict:
			return nil, errors.New("没有可用的共享数据，请在光序更新共享数据后重试")
		case upstream.status == http.StatusTooManyRequests:
			return nil, errors.New("请求过于频繁，请稍后重试")
		}
	}
	return nil, unavailable
}

// do sends a service-authenticated request and decodes a 200 response into out.
// Failures caused by the deployment rather than the user are logged here, without
// any credential.
func (p *personalAPI) do(req *http.Request, limit int64, out any) error {
	req.Header.Set("X-Luminous-Service", p.serviceToken)
	resp, err := p.client.Do(req)
	if err != nil {
		slog.Error("EduApi request failed", "school", p.school, "path", req.URL.Path, "error", err)
		return err
	}
	defer resp.Body.Close()
	body := json.NewDecoder(io.LimitReader(resp.Body, limit))
	if resp.StatusCode == http.StatusOK {
		if err := body.Decode(out); err != nil {
			slog.Error("EduApi returned invalid JSON", "school", p.school, "path", req.URL.Path)
			return errors.New("invalid EduApi response")
		}
		return nil
	}
	var detail struct {
		Error string `json:"error"`
	}
	_ = body.Decode(&detail) // the code is optional; the status decides
	switch {
	case resp.StatusCode == http.StatusForbidden && detail.Error == "service_unauthorized":
		slog.Error("EduApi rejected the service credential, check that its LUMINOUS_INTERNAL_TOKEN equals the service token stored for this school", "school", p.school, "path", req.URL.Path)
	case resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusConflict && detail.Error != "insufficient_scope":
		slog.Warn("EduApi returned an unexpected status", "school", p.school, "path", req.URL.Path, "status", resp.StatusCode)
	}
	return &upstreamError{status: resp.StatusCode, code: detail.Error, retryAfter: resp.Header.Get("Retry-After")}
}
