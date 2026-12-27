package model

import "time"

// ServiceToken is the credential that Luminous presents to the EduApi of one
// school. It is kept out of School, which is returned by public endpoints.
type ServiceToken struct {
	Token     string    `json:"-"`
	UpdatedAt time.Time `json:"updated_at"`
}

type SetServiceTokenRequest struct {
	Token string `json:"token" binding:"required"`
}

// IsValidServiceToken reports whether token is long enough for EduApi to accept
// and can be sent unchanged in an HTTP header.
func IsValidServiceToken(token string) bool {
	if len(token) < 32 || len(token) > 256 {
		return false
	}
	for _, c := range []byte(token) {
		if c <= ' ' || c > '~' {
			return false
		}
	}
	return true
}
