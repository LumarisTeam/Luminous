package repository

import (
	"context"
	"errors"
	"fmt"

	"luminous/internal/model"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrTokenNotFound = errors.New("service token not found")
	ErrTokenInUse    = errors.New("service token is used by another school")
)

// ServiceTokenRepository stores one EduApi credential per school. Every read goes
// to the database, so a change applies to the next request on all instances.
type ServiceTokenRepository interface {
	// FindServiceToken returns ErrTokenNotFound when the school has none.
	FindServiceToken(ctx context.Context, code string) (*model.ServiceToken, error)
	// SetServiceToken returns ErrNotFound for an unknown school and ErrTokenInUse
	// when another school already has the same token.
	SetServiceToken(ctx context.Context, code, token string) (*model.ServiceToken, error)
	DeleteServiceToken(ctx context.Context, code string) error
}

const serviceTokenSchema = `
	CREATE TABLE IF NOT EXISTS school_service_tokens (
		school_code TEXT PRIMARY KEY REFERENCES schools(code) ON DELETE CASCADE,
		token       TEXT NOT NULL UNIQUE,
		updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
	);
`

func (r *PGSchoolRepository) FindServiceToken(ctx context.Context, code string) (*model.ServiceToken, error) {
	var t model.ServiceToken
	err := r.pool.QueryRow(ctx,
		`SELECT token, updated_at FROM school_service_tokens WHERE school_code = $1`, code).Scan(&t.Token, &t.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTokenNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find service token: %w", err)
	}
	return &t, nil
}

func (r *PGSchoolRepository) SetServiceToken(ctx context.Context, code, token string) (*model.ServiceToken, error) {
	t := model.ServiceToken{Token: token}
	err := r.pool.QueryRow(ctx,
		`INSERT INTO school_service_tokens (school_code, token) VALUES ($1, $2)
		 ON CONFLICT (school_code) DO UPDATE SET token = EXCLUDED.token, updated_at = NOW()
		 RETURNING updated_at`, code, token).Scan(&t.UpdatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23503": // foreign_key_violation
			return nil, fmt.Errorf("%w: %s", ErrNotFound, code)
		case "23505": // unique_violation
			return nil, ErrTokenInUse
		}
	}
	if err != nil {
		return nil, fmt.Errorf("set service token: %w", err)
	}
	return &t, nil
}

func (r *PGSchoolRepository) DeleteServiceToken(ctx context.Context, code string) error {
	tag, err := r.pool.Exec(ctx, `DELETE FROM school_service_tokens WHERE school_code = $1`, code)
	if err != nil {
		return fmt.Errorf("delete service token: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrTokenNotFound
	}
	return nil
}
