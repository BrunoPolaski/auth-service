package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ory/fosite"
)

//go:embed extra.sql
var extraSchema string

type store struct{ db *pgxpool.Pool }

type record struct {
	ID             string
	RequestedAt    time.Time
	ClientID       string
	RequestedScope []string
	GrantedScope   []string
	RequestedAud   []string
	GrantedAud     []string
	Form           url.Values
	Session        json.RawMessage
}

func (s *store) GetClient(ctx context.Context, id string) (fosite.Client, error) {
	c := &fosite.DefaultClient{ID: id, Public: true, ResponseTypes: []string{"code"}, Scopes: []string{"offline_access"}, Audience: []string{id}}
	err := s.db.QueryRow(ctx, `SELECT redirect_uris, allowed_flows FROM applications WHERE client_id = $1`, id).
		Scan(&c.RedirectURIs, &c.GrantTypes)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fosite.ErrInvalidClient
	}
	return c, err
}

func (s *store) ClientAssertionJWTValid(ctx context.Context, jti string) error { return nil }

func (s *store) SetClientAssertionJWT(ctx context.Context, jti string, exp time.Time) error {
	return nil
}

func (s *store) put(ctx context.Context, kind, signature string, r fosite.Requester) error {
	session, err := json.Marshal(r.GetSession())
	if err != nil {
		return err
	}
	data, err := json.Marshal(record{
		ID: r.GetID(), RequestedAt: r.GetRequestedAt(), ClientID: r.GetClient().GetID(),
		RequestedScope: r.GetRequestedScopes(), GrantedScope: r.GetGrantedScopes(),
		RequestedAud: r.GetRequestedAudience(), GrantedAud: r.GetGrantedAudience(),
		Form: r.GetRequestForm(), Session: session,
	})
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO fosite_sessions (kind, signature, request_id, data) VALUES ($1, $2, $3, $4)
		ON CONFLICT (kind, signature) DO UPDATE SET data = EXCLUDED.data, active = true`, kind, signature, r.GetID(), data)
	return err
}

func (s *store) get(ctx context.Context, kind, signature string, session fosite.Session) (fosite.Requester, error) {
	var raw []byte
	var active bool
	err := s.db.QueryRow(ctx, `SELECT data, active FROM fosite_sessions WHERE kind = $1 AND signature = $2`, kind, signature).Scan(&raw, &active)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fosite.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var rec record
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(rec.Session, session); err != nil {
		return nil, err
	}
	client, err := s.GetClient(ctx, rec.ClientID)
	if err != nil {
		return nil, err
	}
	req := &fosite.Request{
		ID: rec.ID, RequestedAt: rec.RequestedAt, Client: client, Form: rec.Form, Session: session,
		RequestedScope: rec.RequestedScope, GrantedScope: rec.GrantedScope,
		RequestedAudience: rec.RequestedAud, GrantedAudience: rec.GrantedAud,
	}
	if !active {
		return req, fosite.ErrInvalidatedAuthorizeCode
	}
	return req, nil
}

func (s *store) del(ctx context.Context, kind, signature string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM fosite_sessions WHERE kind = $1 AND signature = $2`, kind, signature)
	return err
}

func (s *store) CreateAuthorizeCodeSession(ctx context.Context, code string, r fosite.Requester) error {
	return s.put(ctx, "code", code, r)
}

func (s *store) GetAuthorizeCodeSession(ctx context.Context, code string, session fosite.Session) (fosite.Requester, error) {
	return s.get(ctx, "code", code, session)
}

func (s *store) InvalidateAuthorizeCodeSession(ctx context.Context, code string) error {
	_, err := s.db.Exec(ctx, `UPDATE fosite_sessions SET active = false WHERE kind = 'code' AND signature = $1`, code)
	return err
}

func (s *store) CreateAccessTokenSession(ctx context.Context, signature string, r fosite.Requester) error {
	return s.put(ctx, "access", signature, r)
}

func (s *store) GetAccessTokenSession(ctx context.Context, signature string, session fosite.Session) (fosite.Requester, error) {
	return s.get(ctx, "access", signature, session)
}

func (s *store) DeleteAccessTokenSession(ctx context.Context, signature string) error {
	return s.del(ctx, "access", signature)
}

func (s *store) CreateRefreshTokenSession(ctx context.Context, signature, accessSignature string, r fosite.Requester) error {
	return s.put(ctx, "refresh", signature, r)
}

func (s *store) GetRefreshTokenSession(ctx context.Context, signature string, session fosite.Session) (fosite.Requester, error) {
	return s.get(ctx, "refresh", signature, session)
}

func (s *store) DeleteRefreshTokenSession(ctx context.Context, signature string) error {
	return s.del(ctx, "refresh", signature)
}

func (s *store) RotateRefreshToken(ctx context.Context, requestID, refreshTokenSignature string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM fosite_sessions WHERE request_id = $1 AND kind IN ('refresh', 'access')`, requestID)
	return err
}

func (s *store) CreatePKCERequestSession(ctx context.Context, signature string, r fosite.Requester) error {
	return s.put(ctx, "pkce", signature, r)
}

func (s *store) GetPKCERequestSession(ctx context.Context, signature string, session fosite.Session) (fosite.Requester, error) {
	return s.get(ctx, "pkce", signature, session)
}

func (s *store) DeletePKCERequestSession(ctx context.Context, signature string) error {
	return s.del(ctx, "pkce", signature)
}

func (s *store) RevokeRefreshToken(ctx context.Context, requestID string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM fosite_sessions WHERE request_id = $1 AND kind = 'refresh'`, requestID)
	return err
}

func (s *store) RevokeAccessToken(ctx context.Context, requestID string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM fosite_sessions WHERE request_id = $1 AND kind = 'access'`, requestID)
	return err
}
