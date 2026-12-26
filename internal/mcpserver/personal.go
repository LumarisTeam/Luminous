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
)

// personalAPI reads user-authorized data from EduApi.
type personalAPI struct {
	baseURL      string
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

// personalToken extracts a personal MCP key from an Authorization header. The
// token is empty for anonymous access, which includes legacy non-lum_ tokens. It
// reports false when the header carries a lum_ token that cannot be a personal
// MCP key, so that a misconfigured client gets an error instead of public tools.
func personalToken(header string) (string, bool) {
	fields := strings.Fields(header)
	if len(fields) == 2 && strings.EqualFold(fields[0], "Bearer") && strings.HasPrefix(fields[1], "lum_mcp_") {
		return fields[1], true
	}
	for _, field := range fields {
		if strings.HasPrefix(field, "lum_") {
			return "", false
		}
	}
	return "", true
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/internal/mcp/introspect", strings.NewReader(string(payload)))
	if err != nil {
		return auth, err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := p.do(req, 65536, &auth); err != nil {
		return authorization{}, err
	}
	if auth.Grant == "" {
		slog.Error("EduApi introspection response has no grant")
		return authorization{}, errors.New("introspection response has no grant")
	}
	return auth, nil
}

func (p *personalAPI) read(ctx context.Context, resource, grant string) (map[string]any, error) {
	unavailable := errors.New("数据服务暂时不可用，请稍后重试")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/v1/internal/me/"+resource, nil)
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
		slog.Error("EduApi request failed", "path", req.URL.Path, "error", err)
		return err
	}
	defer resp.Body.Close()
	body := json.NewDecoder(io.LimitReader(resp.Body, limit))
	if resp.StatusCode == http.StatusOK {
		if err := body.Decode(out); err != nil {
			slog.Error("EduApi returned invalid JSON", "path", req.URL.Path)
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
		slog.Error("EduApi rejected the service credential, check that LUMINOUS_INTERNAL_TOKEN matches on both services", "path", req.URL.Path)
	case resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusConflict && detail.Error != "insufficient_scope":
		slog.Warn("EduApi returned an unexpected status", "path", req.URL.Path, "status", resp.StatusCode)
	}
	return &upstreamError{status: resp.StatusCode, code: detail.Error, retryAfter: resp.Header.Get("Retry-After")}
}
