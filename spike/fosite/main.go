package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"log"
	"net/http"
	"os"

	jose "github.com/go-jose/go-jose/v3"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ory/fosite"
	"github.com/ory/fosite/compose"
	"github.com/ory/fosite/handler/oauth2"
	"github.com/ory/fosite/token/jwt"
	"golang.org/x/crypto/bcrypt"
)

const keyID = "spike-key"

func newServer(ctx context.Context, dsn, issuer string) (http.Handler, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if _, err := pool.Exec(ctx, extraSchema); err != nil {
		return nil, err
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	config := &fosite.Config{
		GlobalSecret:                secret,
		AccessTokenIssuer:           issuer,
		EnforcePKCE:                 true,
		EnforcePKCEForPublicClients: true,
		SendDebugMessagesToClients:  true,
	}
	keyGetter := func(context.Context) (interface{}, error) { return key, nil }
	st := &store{db: pool}
	provider := compose.Compose(config, st, &compose.CommonStrategy{
		CoreStrategy: compose.NewOAuth2JWTStrategy(keyGetter, compose.NewOAuth2HMACStrategy(config), config),
		Signer:       &jwt.DefaultSigner{GetPrivateKey: keyGetter},
	}, compose.OAuth2AuthorizeExplicitFactory, compose.OAuth2RefreshTokenGrantFactory, compose.OAuth2PKCEFactory)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		ar, err := provider.NewAuthorizeRequest(r.Context(), r)
		if err != nil {
			provider.WriteAuthorizeError(r.Context(), w, ar, err)
			return
		}
		userID, permissions, ok := authenticate(r, pool, ar.GetClient().GetID())
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		for _, scope := range ar.GetRequestedScopes() {
			ar.GrantScope(scope)
		}
		ar.GrantAudience(ar.GetClient().GetID())
		session := &oauth2.JWTSession{
			JWTClaims: &jwt.JWTClaims{Subject: userID, Extra: map[string]interface{}{"typ": "access", "permissions": permissions}},
			JWTHeader: &jwt.Headers{Extra: map[string]interface{}{"kid": keyID}},
			Subject:   userID,
		}
		resp, err := provider.NewAuthorizeResponse(r.Context(), ar, session)
		if err != nil {
			provider.WriteAuthorizeError(r.Context(), w, ar, err)
			return
		}
		provider.WriteAuthorizeResponse(r.Context(), w, ar, resp)
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		ar, err := provider.NewAccessRequest(r.Context(), r, &oauth2.JWTSession{})
		if err != nil {
			provider.WriteAccessError(r.Context(), w, ar, err)
			return
		}
		resp, err := provider.NewAccessResponse(r.Context(), ar)
		if err != nil {
			provider.WriteAccessError(r.Context(), w, ar, err)
			return
		}
		provider.WriteAccessResponse(r.Context(), w, ar, resp)
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: keyID, Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"issuer":                                issuer,
			"authorization_endpoint":                issuer + "/authorize",
			"token_endpoint":                        issuer + "/token",
			"jwks_uri":                              issuer + "/jwks",
			"response_types_supported":              []string{"code"},
			"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"code_challenge_methods_supported":      []string{"S256"},
			"token_endpoint_auth_methods_supported": []string{"none"},
		})
	})
	return mux, nil
}

func authenticate(r *http.Request, pool *pgxpool.Pool, clientID string) (string, []string, bool) {
	email, password, ok := r.BasicAuth()
	if !ok {
		return "", nil, false
	}
	var id, hash string
	var permissions []string
	err := pool.QueryRow(r.Context(), `SELECT u.id::text, u.password_hash, m.permissions
		FROM users u JOIN memberships m ON m.user_id = u.id JOIN applications a ON a.id = m.application_id
		WHERE u.email = $1 AND a.client_id = $2`, email, clientID).Scan(&id, &hash, &permissions)
	if err != nil || bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return "", nil, false
	}
	return id, permissions, true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func main() {
	h, err := newServer(context.Background(), os.Getenv("DATABASE_URL"), os.Getenv("ISSUER"))
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(http.ListenAndServe(":8080", h))
}
