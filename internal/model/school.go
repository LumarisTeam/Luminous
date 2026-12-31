package model

import (
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Feature string

const (
	FeatureTimetable     Feature = "timetable"       // 日历功能
	FeatureGradeQuery    Feature = "grade_query"     // 成绩查询
	FeatureGPACalc       Feature = "gpa_calculation" // GPA计算，需要成绩查询功能支持
	FeatureCourseSelect  Feature = "course_schedule" // 课程显示
	FeatureExamSchedule  Feature = "exam_schedule"   // 考试安排
	FeatureLogin         Feature = "login"           // 登录，最基础服务，必须满足
	FeatureBusSchedule   Feature = "bus_schedule"    // 校车时刻表
	FeatureProgram       Feature = "program"         // 培养方案
	FeatureStudyProgress Feature = "study_progress"  // 学业进度
	FeatureElectricity   Feature = "electricity"     // 电费查询
	FeaturePayment       Feature = "payment"         // 校园卡查询
	FeatureMap           Feature = "map"             // 校园地图
)

var validFeatures = map[Feature]bool{
	FeatureTimetable:     true,
	FeatureGradeQuery:    true,
	FeatureGPACalc:       true,
	FeatureCourseSelect:  true,
	FeatureExamSchedule:  true,
	FeatureLogin:         true,
	FeatureBusSchedule:   true,
	FeatureProgram:       true,
	FeatureStudyProgress: true,
	FeatureElectricity:   true,
	FeaturePayment:       true,
	FeatureMap:           true,
}

var schoolCodeRe = regexp.MustCompile(`^[A-Z0-9_-]{1,20}$`)

func IsValidFeature(f Feature) bool {
	return validFeatures[f]
}

func IsValidSchoolCode(code string) bool {
	return schoolCodeRe.MatchString(code)
}

// IsValidURL reports whether raw is an http(s) URL that this server may fetch.
// Private and link-local addresses are rejected because a school's website is
// used as the upstream base URL by the MCP proxy.
func IsValidURL(raw string) bool {
	return isValidHTTPURL(raw, false)
}

// IsValidEduSystemURL reports whether raw is an acceptable educational
// administration system address. An empty value is valid: the field is
// optional, and consumers fall back to the school's website when it is unset.
//
// Unlike IsValidURL this permits private addresses. The URL is only ever
// opened by the client (WebView or browser) and is never fetched by this
// server, so there is no SSRF surface here, while campus systems are often
// reachable only from the campus network.
func IsValidEduSystemURL(raw string) bool {
	return raw == "" || isValidHTTPURL(raw, true)
}

func isValidHTTPURL(raw string, allowPrivate bool) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	if u.User != nil {
		return false
	}
	if allowPrivate {
		return true
	}
	host, _, err := net.SplitHostPort(u.Host)
	if err != nil {
		host = u.Host
	}
	return !isPrivateIP(host)
}

var reservedCIDRs = []string{
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"127.0.0.0/8",
	"169.254.0.0/16",
	"::1/128",
	"fe80::/10",
}

var reservedNets []*net.IPNet

func init() {
	for _, cidr := range reservedCIDRs {
		_, block, err := net.ParseCIDR(cidr)
		if err != nil {
			panic("invalid built-in CIDR: " + cidr)
		}
		reservedNets = append(reservedNets, block)
	}
}

func isPrivateIP(host string) bool {
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, block := range reservedNets {
		if block.Contains(ip) {
			return true
		}
	}
	return false
}

type School struct {
	Assistant    *Assistant `json:"assistant,omitempty"`
	Code         string     `json:"code"`
	Name         string     `json:"name"`
	Website      string     `json:"website"`
	EduSystemURL string     `json:"edu_system_url"`
	Features     []Feature  `json:"features"`
	Enabled      bool       `json:"enabled"`
	WeekStartDay int        `json:"week_start_day"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type CreateSchoolRequest struct {
	Assistant    *Assistant `json:"assistant,omitempty"`
	Code         string     `json:"code" binding:"required"`
	Name         string     `json:"name" binding:"required"`
	Website      string     `json:"website" binding:"required"`
	EduSystemURL string     `json:"edu_system_url"`
	Features     []Feature  `json:"features" binding:"required"`
	WeekStartDay int        `json:"week_start_day"`
}

type UpdateSchoolRequest struct {
	Assistant    json.RawMessage `json:"assistant,omitempty"`
	Name         *string         `json:"name"`
	Website      *string         `json:"website"`
	EduSystemURL *string         `json:"edu_system_url"`
	Features     *[]Feature      `json:"features"`
	Enabled      *bool           `json:"enabled"`
	WeekStartDay *int            `json:"week_start_day"`
}

type Assistant struct {
	Enabled         bool   `json:"enabled"`
	Endpoint        string `json:"endpoint"`
	ProtocolVersion int    `json:"protocol_version"`
}

// Validate at the JSON boundary so seed imports and admin writes agree.
func (a *Assistant) UnmarshalJSON(data []byte) error {
	var raw struct {
		Enabled  *bool           `json:"enabled"`
		Endpoint string          `json:"endpoint"`
		Version  json.RawMessage `json:"protocol_version"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	u, err := url.Parse(raw.Endpoint)
	if err != nil || raw.Enabled == nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw.Endpoint, "?# \\") || strings.HasSuffix(u.Host, ":") || (raw.Version != nil && string(raw.Version) != "1") {
		return errors.New("invalid assistant configuration")
	}
	if u.Port() != "" {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return errors.New("invalid assistant port")
		}
	}
	*a = Assistant{Enabled: *raw.Enabled, Endpoint: raw.Endpoint, ProtocolVersion: 1}
	return nil
}
