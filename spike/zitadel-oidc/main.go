package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"log"
	"net/http"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zitadel/oidc/v3/pkg/op"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/text/language"
)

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
	st := &store{db: pool, key: key}
	var cryptoKey [32]byte
	if _, err := rand.Read(cryptoKey[:]); err != nil {
		return nil, err
	}
	provider, err := op.NewProvider(&op.Config{
		CryptoKey:             cryptoKey,
		CodeMethodS256:        true,
		GrantTypeRefreshToken: true,
		SupportedUILocales:    []language.Tag{language.English},
	}, st, op.StaticIssuer(issuer),
		op.WithAllowInsecure(),
		op.WithCustomEndpoints(op.NewEndpoint("authorize"), op.NewEndpoint("token"), op.NewEndpoint("userinfo"),
			op.NewEndpoint("revoke"), op.NewEndpoint("end_session"), op.NewEndpoint("jwks")),
	)
	if err != nil {
		return nil, err
	}
	callback := op.AuthCallbackURL(provider)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("authRequestID")
		ar, err := st.AuthRequestByID(r.Context(), id)
		if err != nil {
			http.Error(w, "unknown auth request", http.StatusBadRequest)
			return
		}
		userID, ok := authenticate(r, pool, ar.GetClientID())
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if _, err := pool.Exec(r.Context(), `UPDATE auth_requests SET user_id = $2, done = true, auth_time = now() WHERE id = $1`, id, userID); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, callback(r.Context(), id), http.StatusFound)
	})
	mux.Handle("/", provider)
	return mux, nil
}

func authenticate(r *http.Request, pool *pgxpool.Pool, clientID string) (string, bool) {
	email, password, ok := r.BasicAuth()
	if !ok {
		return "", false
	}
	var id, hash string
	err := pool.QueryRow(r.Context(), `SELECT u.id::text, u.password_hash
		FROM users u JOIN memberships m ON m.user_id = u.id JOIN applications a ON a.id = m.application_id
		WHERE u.email = $1 AND a.client_id = $2`, email, clientID).Scan(&id, &hash)
	if err != nil || bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return "", false
	}
	return id, true
}

func main() {
	h, err := newServer(context.Background(), os.Getenv("DATABASE_URL"), os.Getenv("ISSUER"))
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(http.ListenAndServe(":8080", h))
}
