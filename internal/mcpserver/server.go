package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"luminous/internal/config"
	"luminous/internal/model"
	"luminous/internal/repository"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Handler struct{ handler *mcp.StreamableHTTPHandler }

// requestBudget bounds all upstream calls made for one MCP request together. It
// must stay below the HTTP server's WriteTimeout, or the error response is lost.
const requestBudget = 8 * time.Second

const maxRequestBody = 1 << 20 // 1 MB

func NewHandler(repo repository.SchoolRepository, tokens repository.ServiceTokenRepository, release config.ReleaseConfig) http.Handler {
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return newHandler(repo, tokens, release, client, requestBudget)
}

func newHandler(repo repository.SchoolRepository, tokens repository.ServiceTokenRepository, release config.ReleaseConfig, client *http.Client, budget time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deadline := time.Now().Add(budget)
		var auth authorization
		var personal *personalAPI
		key, ok := parsePersonalKey(r.Header.Get("Authorization"))
		if !ok {
			unauthorized(w)
			return
		}
		if key.token != "" {
			ctx, cancel := context.WithDeadline(r.Context(), deadline)
			var err error
			personal, err = newPersonalAPI(ctx, repo, tokens, client, key.school)
			if err == nil {
				auth, err = personal.introspect(ctx, key.token)
			}
			cancel()
			if err != nil {
				writeAuthError(w, err)
				return
			}
		}
		server := mcp.NewServer(&mcp.Implementation{Name: "luminous-mcp-server", Version: "1.1.0"}, nil)
		// The deadline goes on the tool context, not on the HTTP request: the SDK
		// answers an expired request context with an empty response.
		server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
				ctx, cancel := context.WithDeadline(ctx, deadline)
				defer cancel()
				return next(ctx, method, req)
			}
		})
		api := &API{repo: repo, client: client, release: release}
		mcp.AddTool(server, &mcp.Tool{Name: "query_school", Description: "查询学校详情。"}, api.querySchool)
		mcp.AddTool(server, &mcp.Tool{Name: "list_schools", Description: "列出学校。"}, api.listSchools)
		mcp.AddTool(server, &mcp.Tool{Name: "get_app_info", Description: "查询 App 版本。"}, api.appInfo)
		for _, scope := range auth.Scopes {
			tool, known := personalTools[scope]
			if !known {
				continue
			}
			mcp.AddTool(server, &mcp.Tool{Name: tool.name, Description: tool.description + "优先实时读取教务数据，失败时回退到最近一次保存的数据，syncedAt 是数据获取时间。"}, func(ctx context.Context, _ *mcp.CallToolRequest, args map[string]any) (*mcp.CallToolResult, any, error) {
				if len(args) > 0 {
					return fail(errors.New("此工具不接受身份或 Cookie 参数"))
				}
				data, err := personal.read(ctx, tool.resource, auth.Grant)
				if err != nil {
					return fail(err)
				}
				return result(data)
			})
		}
		mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, MaxRequestBodyBytes: maxRequestBody}).ServeHTTP(w, r)
	})
}

// personalTools maps a scope granted to a key to the tool it unlocks. Scopes that
// only widen the fields of another tool, such as exams.seat:read, have no entry.
var personalTools = map[string]struct{ resource, name, description string }{
	"courses:read":  {"courses", "get_course", "读取当前用户本学期的课程表，含上课周次、星期、节次、地点和教师。"},
	"exams:read":    {"exams", "get_exam_arrangements", "读取当前用户的考试安排，含时间和地点。"},
	"scores:read":   {"scores", "get_scores", "读取当前用户各学期的成绩、绩点和学分。isMinor 表示辅修。"},
	"progress:read": {"progress", "get_study_progress", "读取当前用户的学业进度，即培养方案各模块要求、已修和在修的学分。"},
	"program:read":  {"program", "get_training_program", "读取当前用户培养方案中的课程及建议修读学期。"},
}

type QuerySchoolArgs struct {
	SchoolCode string `json:"school_code" jsonschema:"学校代码，例如 XAUAT"`
}
type BusArgs struct {
	SchoolCode string `json:"school_code" jsonschema:"学校代码"`
	Loc        string `json:"loc,omitempty" jsonschema:"校区，默认 ALL"`
	Time       string `json:"time,omitempty" jsonschema:"日期，格式 YYYY-MM-DD"`
}
type ElectricityArgs struct {
	SchoolCode string `json:"school_code" jsonschema:"学校代码"`
	URL        string `json:"url,omitempty" jsonschema:"充值页面 URL，可选"`
}

type API struct {
	repo    repository.SchoolRepository
	client  *http.Client
	release config.ReleaseConfig
}

func result(v any) (*mcp.CallToolResult, any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}, StructuredContent: json.RawMessage(b)}, v, nil
}
func fail(err error) (*mcp.CallToolResult, any, error) {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil, nil
}
func (a *API) school(ctx context.Context, code, feature string) (*model.School, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if !model.IsValidSchoolCode(code) {
		return nil, errors.New("school_code 无效")
	}
	s, err := a.repo.FindByCode(ctx, code)
	if err != nil || !s.Enabled {
		return nil, errors.New("学校不存在或未启用")
	}
	if feature == "" {
		return s, nil
	}
	for _, f := range s.Features {
		if string(f) == feature {
			return s, nil
		}
	}
	return nil, fmt.Errorf("学校不支持 %s 功能", feature)
}
func base(website string) (string, error) {
	u, err := url.Parse(strings.TrimRight(website, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("学校 website 无效")
	}
	if !strings.HasSuffix(u.Path, "/v1") {
		u.Path = strings.TrimRight(u.Path, "/") + "/v1"
	}
	return strings.TrimRight(u.String(), "/"), nil
}
func (a *API) request(ctx context.Context, s *model.School, path string, q url.Values) (any, error) {
	b, err := base(s.Website)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(b + "/" + strings.TrimLeft(path, "/"))
	if err != nil {
		return nil, err
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-language", "zh-CN")
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("上游请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("上游返回 HTTP %d", resp.StatusCode)
	}
	var env struct {
		Data    json.RawMessage `json:"data"`
		Code    int             `json:"code"`
		Message string          `json:"message"`
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, 1<<20))
	if err := dec.Decode(&env); err != nil {
		return nil, errors.New("上游返回无效 JSON")
	}
	if env.Code != 0 {
		return nil, fmt.Errorf("上游业务错误: %s", env.Message)
	}
	var v any
	if len(env.Data) == 0 || string(env.Data) == "null" {
		return nil, nil
	}
	if err := json.Unmarshal(env.Data, &v); err != nil {
		return nil, errors.New("上游 data 无效")
	}
	return v, nil
}
func (a *API) querySchool(ctx context.Context, _ *mcp.CallToolRequest, x *QuerySchoolArgs) (*mcp.CallToolResult, any, error) {
	s, e := a.school(ctx, x.SchoolCode, "")
	if e != nil {
		return fail(e)
	}
	return result(s)
}
func (a *API) listSchools(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	s, e := a.repo.FindEnabled(ctx)
	if e != nil {
		return fail(e)
	}
	if s == nil {
		s = []*model.School{}
	}
	// structuredContent must be a JSON object in protocol 2025-06-18.
	return result(map[string]any{"schools": s})
}
func (a *API) appInfo(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	u := a.release.APIURL
	if u == "" {
		u = fmt.Sprintf("https://appapi.xauat.site/api/App/%s/latest?channelId=%s", a.release.AppUUID, a.release.ChannelID)
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if e != nil {
		return fail(e)
	}
	r, e := a.client.Do(req)
	if e != nil {
		return fail(e)
	}
	defer r.Body.Close()
	var v any
	if r.StatusCode != 200 || json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&v) != nil {
		return fail(errors.New("获取 App 信息失败"))
	}
	return result(v)
}
func (a *API) bus(ctx context.Context, _ *mcp.CallToolRequest, x *BusArgs) (*mcp.CallToolResult, any, error) {
	s, e := a.school(ctx, x.SchoolCode, "bus_schedule")
	if e != nil {
		return fail(e)
	}
	p := "bus/NewData"
	if x.Time != "" {
		p += "/" + url.PathEscape(x.Time)
	}
	q := url.Values{}
	if x.Loc == "" {
		x.Loc = "ALL"
	}
	q.Set("loc", x.Loc)
	v, e := a.request(ctx, s, p, q)
	if e != nil {
		return fail(e)
	}
	return result(v)
}
func (a *API) electricity(ctx context.Context, _ *mcp.CallToolRequest, x *ElectricityArgs) (*mcp.CallToolResult, any, error) {
	s, e := a.school(ctx, x.SchoolCode, "electricity")
	if e != nil {
		return fail(e)
	}
	q := url.Values{}
	if x.URL != "" {
		q.Set("url", x.URL)
	}
	b, e := a.request(ctx, s, "electricity", q)
	if e != nil {
		return fail(e)
	}
	w, e := a.request(ctx, s, "electricity/WeeklyData", q)
	if e != nil {
		return fail(e)
	}
	return result(map[string]any{"balance": b, "weekly": w})
}
