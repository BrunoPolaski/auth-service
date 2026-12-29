package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"

	jose "github.com/go-jose/go-jose/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	clientID    = "links-app"
	redirectURI = "http://localhost:9999/callback"
)

func startServer(t *testing.T) *httptest.Server {
	t.Helper()
	ts := httptest.NewUnstartedServer(nil)
	h, err := newServer(context.Background(), os.Getenv("DATABASE_URL"), "http://"+ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ts.Config.Handler = h
	ts.Start()
	t.Cleanup(ts.Close)
	return ts
}

func pkce() (verifier, challenge string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func authorize(t *testing.T, ts *httptest.Server, redirect, challenge string) *http.Response {
	t.Helper()
	q := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect},
		"state": {"spike-state-123"}, "scope": {"offline_access"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
	}
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/authorize?"+q.Encode(), nil)
	req.SetBasicAuth("alice@example.com", "spike-password")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for i := 0; i < 5; i++ {
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		loc := resp.Header.Get("Location")
		if resp.StatusCode < 300 || resp.StatusCode > 399 || strings.HasPrefix(loc, "http://localhost:9999/") {
			return resp
		}
		next, _ := req.URL.Parse(loc)
		req, _ = http.NewRequest(http.MethodGet, next.String(), nil)
		req.SetBasicAuth("alice@example.com", "spike-password")
	}
	t.Fatal("too many redirects")
	return nil
}

func exchange(t *testing.T, ts *httptest.Server, code, verifier string) (int, map[string]any) {
	t.Helper()
	resp, err := http.PostForm(ts.URL+"/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirectURI},
		"client_id": {clientID}, "code_verifier": {verifier},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body
}

func authCode(t *testing.T, ts *httptest.Server, challenge string) string {
	t.Helper()
	resp := authorize(t, ts, redirectURI, challenge)
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || loc.Query().Get("code") == "" {
		t.Fatalf("no code in redirect: status %d location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if loc.Query().Get("state") != "spike-state-123" {
		t.Fatalf("state not echoed: %q", loc.Query().Get("state"))
	}
	return loc.Query().Get("code")
}

func TestAuthorizationCodePKCE(t *testing.T) {
	ts := startServer(t)
	verifier, challenge := pkce()
	status, body := exchange(t, ts, authCode(t, ts, challenge), verifier)
	if status != http.StatusOK {
		t.Fatalf("token status %d body %v", status, body)
	}

	jwks, err := http.Get(ts.URL + "/jwks")
	if err != nil {
		t.Fatal(err)
	}
	var set jose.JSONWebKeySet
	if err := json.NewDecoder(jwks.Body).Decode(&set); err != nil {
		t.Fatal(err)
	}
	sig, err := jose.ParseSigned(body["access_token"].(string))
	if err != nil {
		t.Fatal(err)
	}
	keys := set.Key(sig.Signatures[0].Header.KeyID)
	if len(keys) != 1 {
		t.Fatalf("kid %q not in jwks", sig.Signatures[0].Header.KeyID)
	}
	payload, err := sig.Verify(keys[0])
	if err != nil {
		t.Fatalf("signature does not verify against /jwks: %v", err)
	}
	var claims struct {
		Sub         string   `json:"sub"`
		Aud         []string `json:"aud"`
		Typ         string   `json:"typ"`
		Permissions []string `json:"permissions"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}
	if claims.Sub != "11111111-1111-1111-1111-111111111111" {
		t.Errorf("sub = %q", claims.Sub)
	}
	if !reflect.DeepEqual(claims.Aud, []string{clientID}) {
		t.Errorf("aud = %v", claims.Aud)
	}
	if claims.Typ != "access" {
		t.Errorf("typ = %q", claims.Typ)
	}
	if !reflect.DeepEqual(claims.Permissions, []string{"links:read", "links:write"}) {
		t.Errorf("permissions = %v", claims.Permissions)
	}
}

func TestWrongCodeVerifier(t *testing.T) {
	ts := startServer(t)
	_, challenge := pkce()
	wrong, _ := pkce()
	status, body := exchange(t, ts, authCode(t, ts, challenge), wrong)
	if status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Fatalf("status %d body %v", status, body)
	}
}

func TestUnregisteredRedirectURI(t *testing.T) {
	ts := startServer(t)
	_, challenge := pkce()
	resp := authorize(t, ts, "http://localhost:9999/other", challenge)
	if resp.StatusCode < 400 {
		t.Fatalf("status %d, want an error", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); strings.Contains(loc, "localhost:9999") {
		t.Fatalf("redirected to %q", loc)
	}
}

func refresh(t *testing.T, ts *httptest.Server, token string) (int, map[string]any) {
	t.Helper()
	resp, err := http.PostForm(ts.URL+"/token", url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {token}, "client_id": {clientID},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body
}

func firstTokens(t *testing.T, ts *httptest.Server) map[string]any {
	t.Helper()
	verifier, challenge := pkce()
	status, body := exchange(t, ts, authCode(t, ts, challenge), verifier)
	if status != http.StatusOK || body["refresh_token"] == nil {
		t.Fatalf("token status %d body %v", status, body)
	}
	return body
}

func TestRefreshTokenRotation(t *testing.T) {
	ts := startServer(t)
	old := firstTokens(t, ts)["refresh_token"].(string)
	status, second := refresh(t, ts, old)
	if status != http.StatusOK {
		t.Fatalf("refresh status %d body %v", status, second)
	}
	if second["refresh_token"] == nil || second["refresh_token"] == old {
		t.Fatalf("refresh token not rotated: %v", second)
	}
	if status, body := refresh(t, ts, old); status != http.StatusBadRequest {
		t.Fatalf("old refresh token accepted: status %d body %v", status, body)
	}
}

func TestRefreshKeepsStalePermissions(t *testing.T) {
	ts := startServer(t)
	pool, err := pgxpool.New(context.Background(), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	set := func(p []string) {
		if _, err := pool.Exec(context.Background(), `UPDATE memberships SET permissions = $1`, p); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { set([]string{"links:read", "links:write"}) })
	old := firstTokens(t, ts)["refresh_token"].(string)
	set([]string{"links:read"})
	status, body := refresh(t, ts, old)
	if status != http.StatusOK {
		t.Fatalf("refresh status %d body %v", status, body)
	}
	sig, err := jose.ParseSigned(body["access_token"].(string))
	if err != nil {
		t.Fatal(err)
	}
	var claims struct {
		Permissions []string `json:"permissions"`
	}
	if err := json.Unmarshal(sig.UnsafePayloadWithoutVerification(), &claims); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(claims.Permissions, []string{"links:read", "links:write"}) {
		t.Errorf("permissions after refresh = %v, want the stale [links:read links:write]", claims.Permissions)
	}
}
