package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	_ "embed"
	"encoding/base64"
	"errors"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
)

//go:embed extra.sql
var extraSchema string

const (
	keyID        = "spike-key"
	accessTTL    = 5 * time.Minute
	refreshTTL   = 24 * time.Hour
	errNoSupport = "not supported in the spike"
)

type store struct {
	db  *pgxpool.Pool
	key *rsa.PrivateKey
}

type authRequest struct {
	id, clientID, redirectURI, state, nonce, userID string
	challenge, method                               string
	scopes                                          []string
	done                                            bool
	authTime                                        time.Time
}

func (a *authRequest) GetID() string                      { return a.id }
func (a *authRequest) GetACR() string                     { return "" }
func (a *authRequest) GetAMR() []string                   { return []string{"pwd"} }
func (a *authRequest) GetAudience() []string              { return []string{a.clientID} }
func (a *authRequest) GetAuthTime() time.Time             { return a.authTime }
func (a *authRequest) GetClientID() string                { return a.clientID }
func (a *authRequest) GetNonce() string                   { return a.nonce }
func (a *authRequest) GetRedirectURI() string             { return a.redirectURI }
func (a *authRequest) GetResponseType() oidc.ResponseType { return oidc.ResponseTypeCode }
func (a *authRequest) GetResponseMode() oidc.ResponseMode { return "" }
func (a *authRequest) GetScopes() []string                { return a.scopes }
func (a *authRequest) GetState() string                   { return a.state }
func (a *authRequest) GetSubject() string                 { return a.userID }
func (a *authRequest) Done() bool                         { return a.done }
func (a *authRequest) GetCodeChallenge() *oidc.CodeChallenge {
	return &oidc.CodeChallenge{Challenge: a.challenge, Method: oidc.CodeChallengeMethod(a.method)}
}

type refreshRequest struct {
	token, userID, clientID string
	scopes                  []string
	authTime                time.Time
}

func (r *refreshRequest) GetAMR() []string            { return []string{"pwd"} }
func (r *refreshRequest) GetAudience() []string       { return []string{r.clientID} }
func (r *refreshRequest) GetAuthTime() time.Time      { return r.authTime }
func (r *refreshRequest) GetClientID() string         { return r.clientID }
func (r *refreshRequest) GetScopes() []string         { return r.scopes }
func (r *refreshRequest) GetSubject() string          { return r.userID }
func (r *refreshRequest) SetCurrentScopes(s []string) { r.scopes = s }

const authRequestColumns = `id::text, client_id, redirect_uri, scopes, state, nonce, code_challenge,
	code_challenge_method, coalesce(user_id::text, ''), done, coalesce(auth_time, 'epoch')`

func scanAuthRequest(row pgx.Row) (*authRequest, error) {
	a := &authRequest{}
	err := row.Scan(&a.id, &a.clientID, &a.redirectURI, &a.scopes, &a.state, &a.nonce, &a.challenge,
		&a.method, &a.userID, &a.done, &a.authTime)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errors.New("auth request not found")
	}
	return a, err
}

func (s *store) CreateAuthRequest(ctx context.Context, r *oidc.AuthRequest, userID string) (op.AuthRequest, error) {
	return scanAuthRequest(s.db.QueryRow(ctx, `INSERT INTO auth_requests
		(id, client_id, redirect_uri, scopes, state, nonce, code_challenge, code_challenge_method)
		VALUES (gen_random_uuid()::text, $1, $2, $3, $4, $5, $6, $7) RETURNING `+authRequestColumns,
		r.ClientID, r.RedirectURI, []string(r.Scopes), r.State, r.Nonce, r.CodeChallenge, string(r.CodeChallengeMethod)))
}

func (s *store) AuthRequestByID(ctx context.Context, id string) (op.AuthRequest, error) {
	return scanAuthRequest(s.db.QueryRow(ctx, `SELECT `+authRequestColumns+` FROM auth_requests WHERE id = $1`, id))
}

func (s *store) AuthRequestByCode(ctx context.Context, code string) (op.AuthRequest, error) {
	return scanAuthRequest(s.db.QueryRow(ctx, `SELECT `+authRequestColumns+` FROM auth_requests WHERE code = $1`, code))
}

func (s *store) SaveAuthCode(ctx context.Context, id, code string) error {
	_, err := s.db.Exec(ctx, `UPDATE auth_requests SET code = $2 WHERE id = $1`, id, code)
	return err
}

func (s *store) DeleteAuthRequest(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM auth_requests WHERE id = $1`, id)
	return err
}

func (s *store) CreateAccessToken(ctx context.Context, r op.TokenRequest) (string, time.Time, error) {
	return randomToken(), time.Now().Add(accessTTL), nil
}

func (s *store) CreateAccessAndRefreshTokens(ctx context.Context, r op.TokenRequest, current string) (string, string, time.Time, error) {
	clientID, authTime := "", time.Now()
	switch req := r.(type) {
	case op.AuthRequest:
		clientID, authTime = req.GetClientID(), req.GetAuthTime()
	case op.RefreshTokenRequest:
		clientID, authTime = req.GetClientID(), req.GetAuthTime()
	}
	next := randomToken()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", "", time.Time{}, err
	}
	defer tx.Rollback(ctx)
	if current != "" {
		if _, err := tx.Exec(ctx, `DELETE FROM refresh_tokens WHERE token = $1`, current); err != nil {
			return "", "", time.Time{}, err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO refresh_tokens (token, request_id, user_id, client_id, scopes, auth_time, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, next, "", r.GetSubject(), clientID, r.GetScopes(), authTime, time.Now().Add(refreshTTL)); err != nil {
		return "", "", time.Time{}, err
	}
	return randomToken(), next, time.Now().Add(accessTTL), tx.Commit(ctx)
}

func (s *store) TokenRequestByRefreshToken(ctx context.Context, token string) (op.RefreshTokenRequest, error) {
	r := &refreshRequest{token: token}
	err := s.db.QueryRow(ctx, `SELECT user_id::text, client_id, scopes, auth_time FROM refresh_tokens
		WHERE token = $1 AND expires_at > now()`, token).Scan(&r.userID, &r.clientID, &r.scopes, &r.authTime)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, op.ErrInvalidRefreshToken
	}
	return r, err
}

func (s *store) TerminateSession(ctx context.Context, userID, clientID string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM refresh_tokens WHERE user_id = $1 AND client_id = $2`, userID, clientID)
	return err
}

func (s *store) RevokeToken(ctx context.Context, token, userID, clientID string) *oidc.Error {
	if _, err := s.db.Exec(ctx, `DELETE FROM refresh_tokens WHERE token = $1 AND client_id = $2`, token, clientID); err != nil {
		return oidc.ErrServerError().WithParent(err)
	}
	return nil
}

func (s *store) GetRefreshTokenInfo(ctx context.Context, clientID, token string) (string, string, error) {
	var userID string
	err := s.db.QueryRow(ctx, `SELECT user_id::text FROM refresh_tokens WHERE token = $1 AND client_id = $2`, token, clientID).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", op.ErrInvalidRefreshToken
	}
	return userID, token, err
}

type signingKey struct{ key *rsa.PrivateKey }

func (k signingKey) SignatureAlgorithm() jose.SignatureAlgorithm { return jose.RS256 }
func (k signingKey) Key() any                                    { return k.key }
func (k signingKey) ID() string                                  { return keyID }

type publicKey struct{ key *rsa.PublicKey }

func (k publicKey) ID() string                         { return keyID }
func (k publicKey) Algorithm() jose.SignatureAlgorithm { return jose.RS256 }
func (k publicKey) Use() string                        { return "sig" }
func (k publicKey) Key() any                           { return k.key }

func (s *store) SigningKey(context.Context) (op.SigningKey, error) { return signingKey{s.key}, nil }

func (s *store) SignatureAlgorithms(context.Context) ([]jose.SignatureAlgorithm, error) {
	return []jose.SignatureAlgorithm{jose.RS256}, nil
}

func (s *store) KeySet(context.Context) ([]op.Key, error) {
	return []op.Key{publicKey{&s.key.PublicKey}}, nil
}

func (s *store) GetClientByClientID(ctx context.Context, id string) (op.Client, error) {
	c := &client{id: id}
	err := s.db.QueryRow(ctx, `SELECT redirect_uris, allowed_flows FROM applications WHERE client_id = $1`, id).
		Scan(&c.redirectURIs, &c.flows)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errors.New("client not found")
	}
	return c, err
}

func (s *store) AuthorizeClientIDSecret(ctx context.Context, clientID, secret string) error {
	return errors.New(errNoSupport)
}

func (s *store) SetUserinfoFromScopes(ctx context.Context, u *oidc.UserInfo, userID, clientID string, scopes []string) error {
	u.Subject = userID
	return nil
}

func (s *store) SetUserinfoFromToken(ctx context.Context, u *oidc.UserInfo, tokenID, subject, origin string) error {
	u.Subject = subject
	return nil
}

func (s *store) SetIntrospectionFromToken(ctx context.Context, i *oidc.IntrospectionResponse, tokenID, subject, clientID string) error {
	i.Subject = subject
	i.Active = true
	return nil
}

func (s *store) GetPrivateClaimsFromScopes(ctx context.Context, userID, clientID string, scopes []string) (map[string]any, error) {
	var permissions []string
	err := s.db.QueryRow(ctx, `SELECT m.permissions FROM memberships m JOIN applications a ON a.id = m.application_id
		WHERE m.user_id = $1 AND a.client_id = $2`, userID, clientID).Scan(&permissions)
	if err != nil {
		return nil, err
	}
	return map[string]any{"typ": "access", "permissions": permissions}, nil
}

func (s *store) GetKeyByIDAndClientID(ctx context.Context, keyID, clientID string) (*jose.JSONWebKey, error) {
	return nil, errors.New(errNoSupport)
}

func (s *store) ValidateJWTProfileScopes(ctx context.Context, userID string, scopes []string) ([]string, error) {
	return nil, errors.New(errNoSupport)
}

func (s *store) Health(ctx context.Context) error { return s.db.Ping(ctx) }

func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
