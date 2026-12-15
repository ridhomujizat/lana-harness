package codex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func fakeJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
}

func tokenJWT(t *testing.T, exp time.Time, extra map[string]any) string {
	t.Helper()
	claims := map[string]any{"exp": exp.Unix(), "iat": time.Now().Unix()}
	for k, v := range extra {
		claims[k] = v
	}
	return fakeJWT(t, claims)
}

func writeAuthFile(t *testing.T, home string, doc map[string]any) {
	t.Helper()
	data, err := json.Marshal(doc)
	if err != nil {
		t.Errorf("marshal auth: %v", err)
		return
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Errorf("mkdir home: %v", err)
		return
	}
	if err := os.WriteFile(filepath.Join(home, "auth.json"), data, 0o600); err != nil {
		t.Errorf("write auth: %v", err)
	}
}

func chatgptAuth(idToken, accessToken, refreshToken, accountID string) map[string]any {
	return map[string]any{
		"OPENAI_API_KEY": nil,
		"auth_mode":      "chatgpt",
		"last_refresh":   time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano),
		"tokens": map[string]any{
			"id_token":         idToken,
			"access_token":     accessToken,
			"refresh_token":    refreshToken,
			"account_id":       accountID,
			"login_owner_id":   "owner-1",
			"oauth_provenance": map[string]any{"source": "test"},
		},
	}
}

func readAuthFile(t *testing.T, home string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, "auth.json"))
	if err != nil {
		t.Fatalf("read auth: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("unmarshal auth: %v", err)
	}
	return doc
}

func tokensOf(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	tokens, ok := doc["tokens"].(map[string]any)
	if !ok {
		t.Fatalf("tokens is %T", doc["tokens"])
	}
	return tokens
}

func assertNoSecrets(t *testing.T, err error, secrets ...string) {
	t.Helper()
	if err == nil {
		return
	}
	msg := err.Error()
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		if strings.Contains(msg, secret) {
			t.Errorf("error leaks a token value: %q", msg)
		}
	}
}

func TestTokenValidWithoutRefresh(t *testing.T) {
	home := t.TempDir()
	access := tokenJWT(t, time.Now().Add(time.Hour), nil)
	id := fakeJWT(t, map[string]any{"email": "owner@example.com"})
	writeAuthFile(t, home, chatgptAuth(id, access, "rt_valid", "acct-1"))

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "unexpected refresh", http.StatusInternalServerError)
	}))
	defer srv.Close()

	auth := NewAuth(home, AuthOptions{TokenURL: srv.URL})
	creds, err := auth.Token(context.Background())
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	if creds.AccessToken != access {
		t.Errorf("access = %q, want %q", creds.AccessToken, access)
	}
	if creds.AccountID != "acct-1" {
		t.Errorf("account = %q, want acct-1", creds.AccountID)
	}
	if got := hits.Load(); got != 0 {
		t.Errorf("token server hit %d times, want 0", got)
	}
}

func TestRefreshOncePreservesFile(t *testing.T) {
	home := t.TempDir()
	oldAccess := tokenJWT(t, time.Now().Add(-time.Minute), nil)
	oldID := fakeJWT(t, map[string]any{"email": "old@example.com"})
	writeAuthFile(t, home, chatgptAuth(oldID, oldAccess, "rt_old", "acct-1"))

	newAccess := tokenJWT(t, time.Now().Add(time.Hour), nil)
	newID := fakeJWT(t, map[string]any{"email": "new@example.com"})

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var body struct {
			ClientID     string `json:"client_id"`
			GrantType    string `json:"grant_type"`
			RefreshToken string `json:"refresh_token"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode refresh body: %v", err)
		}
		if body.ClientID != defaultClientID {
			t.Errorf("client_id = %q, want %q", body.ClientID, defaultClientID)
		}
		if body.GrantType != "refresh_token" {
			t.Errorf("grant_type = %q, want refresh_token", body.GrantType)
		}
		if body.RefreshToken != "rt_old" {
			t.Errorf("refresh_token = %q, want rt_old", body.RefreshToken)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id_token":      newID,
			"access_token":  newAccess,
			"refresh_token": "rt_new",
		})
	}))
	defer srv.Close()

	auth := NewAuth(home, AuthOptions{TokenURL: srv.URL})
	creds, err := auth.Token(context.Background())
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	if creds.AccessToken != newAccess {
		t.Errorf("access = %q, want refreshed token", creds.AccessToken)
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("token server hit %d times, want 1", got)
	}

	doc := readAuthFile(t, home)
	if doc["auth_mode"] != "chatgpt" {
		t.Errorf("auth_mode = %v, want chatgpt", doc["auth_mode"])
	}
	if v, ok := doc["OPENAI_API_KEY"]; !ok || v != nil {
		t.Errorf("OPENAI_API_KEY = %v (present=%v), want null", v, ok)
	}
	tokens := tokensOf(t, doc)
	if tokens["access_token"] != newAccess {
		t.Errorf("file access_token not refreshed")
	}
	if tokens["id_token"] != newID {
		t.Errorf("file id_token not refreshed")
	}
	if tokens["refresh_token"] != "rt_new" {
		t.Errorf("file refresh_token = %v, want rt_new", tokens["refresh_token"])
	}
	if tokens["account_id"] != "acct-1" {
		t.Errorf("account_id changed: %v", tokens["account_id"])
	}
	if tokens["login_owner_id"] != "owner-1" {
		t.Errorf("login_owner_id not preserved: %v", tokens["login_owner_id"])
	}
	prov, ok := tokens["oauth_provenance"].(map[string]any)
	if !ok || prov["source"] != "test" {
		t.Errorf("oauth_provenance not preserved: %v", tokens["oauth_provenance"])
	}

	lastRefresh, _ := doc["last_refresh"].(string)
	parsed, err := time.Parse(time.RFC3339Nano, lastRefresh)
	if err != nil {
		t.Fatalf("last_refresh %q is not RFC3339Nano: %v", lastRefresh, err)
	}
	if time.Since(parsed) > time.Minute {
		t.Errorf("last_refresh is stale: %v", parsed)
	}
	if parsed.Location() != time.UTC {
		t.Errorf("last_refresh is not UTC: %v", parsed.Location())
	}

	info, err := os.Stat(filepath.Join(home, "auth.json"))
	if err != nil {
		t.Fatalf("stat auth.json: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("auth.json mode = %o, want 600", mode)
	}
}

func TestRefreshDiscardsResultWhenFileChanges(t *testing.T) {
	home := t.TempDir()
	oldAccess := tokenJWT(t, time.Now().Add(-time.Minute), nil)
	oldID := fakeJWT(t, map[string]any{"email": "old@example.com"})
	writeAuthFile(t, home, chatgptAuth(oldID, oldAccess, "rt_old", "acct-1"))

	otherAccess := tokenJWT(t, time.Now().Add(2*time.Hour), nil)
	otherID := fakeJWT(t, map[string]any{"email": "other@example.com"})
	serverAccess := tokenJWT(t, time.Now().Add(3*time.Hour), nil)
	serverID := fakeJWT(t, map[string]any{"email": "server@example.com"})

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		// Another writer commits a different login while we are on the wire.
		writeAuthFile(t, home, chatgptAuth(otherID, otherAccess, "rt_other", "acct-other"))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id_token":      serverID,
			"access_token":  serverAccess,
			"refresh_token": "rt_server",
		})
	}))
	defer srv.Close()

	auth := NewAuth(home, AuthOptions{TokenURL: srv.URL})
	creds, err := auth.Token(context.Background())
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	if creds.AccessToken != otherAccess {
		t.Errorf("used the server result, want the file tokens")
	}
	if creds.AccountID != "acct-other" {
		t.Errorf("account = %q, want acct-other", creds.AccountID)
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("token server hit %d times, want 1", got)
	}
}

func TestRefreshInvalidGrantSignsOut(t *testing.T) {
	home := t.TempDir()
	access := tokenJWT(t, time.Now().Add(-time.Minute), nil)
	refresh := "rt_rejected_value"
	id := fakeJWT(t, map[string]any{"email": "owner@example.com"})
	writeAuthFile(t, home, chatgptAuth(id, access, refresh, "acct-1"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
	}))
	defer srv.Close()

	auth := NewAuth(home, AuthOptions{TokenURL: srv.URL})
	_, err := auth.Token(context.Background())
	if !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("err = %v, want ErrNotSignedIn", err)
	}
	assertNoSecrets(t, err, access, id, refresh)
}

func TestRefreshReusedUsesChangedFile(t *testing.T) {
	home := t.TempDir()
	oldAccess := tokenJWT(t, time.Now().Add(-time.Minute), nil)
	oldID := fakeJWT(t, map[string]any{"email": "old@example.com"})
	writeAuthFile(t, home, chatgptAuth(oldID, oldAccess, "rt_old", "acct-1"))

	otherAccess := tokenJWT(t, time.Now().Add(time.Hour), nil)
	otherID := fakeJWT(t, map[string]any{"email": "other@example.com"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeAuthFile(t, home, chatgptAuth(otherID, otherAccess, "rt_other", "acct-other"))
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"refresh_token_reused"}}`))
	}))
	defer srv.Close()

	auth := NewAuth(home, AuthOptions{TokenURL: srv.URL})
	creds, err := auth.Token(context.Background())
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	if creds.AccessToken != otherAccess {
		t.Errorf("access = %q, want the changed file token", creds.AccessToken)
	}
	if creds.AccountID != "acct-other" {
		t.Errorf("account = %q, want acct-other", creds.AccountID)
	}
}

func TestParallelTokenRefreshesOnce(t *testing.T) {
	home := t.TempDir()
	oldAccess := tokenJWT(t, time.Now().Add(-time.Minute), nil)
	oldID := fakeJWT(t, map[string]any{"email": "old@example.com"})
	writeAuthFile(t, home, chatgptAuth(oldID, oldAccess, "rt_old", "acct-1"))

	newAccess := tokenJWT(t, time.Now().Add(time.Hour), nil)
	newID := fakeJWT(t, map[string]any{"email": "new@example.com"})
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(30 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id_token":      newID,
			"access_token":  newAccess,
			"refresh_token": "rt_new",
		})
	}))
	defer srv.Close()

	auth := NewAuth(home, AuthOptions{TokenURL: srv.URL})

	const n = 10
	var wg sync.WaitGroup
	errs := make([]error, n)
	tokens := make([]string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			creds, err := auth.Token(context.Background())
			errs[i] = err
			tokens[i] = creds.AccessToken
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		if tokens[i] != newAccess {
			t.Errorf("call %d access = %q, want the refreshed token", i, tokens[i])
		}
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("token server hit %d times, want 1", got)
	}
}

func TestAPIKeyFileNotSignedIn(t *testing.T) {
	home := t.TempDir()
	writeAuthFile(t, home, map[string]any{
		"OPENAI_API_KEY": "sk-fake-key",
		"auth_mode":      "apikey",
	})

	auth := NewAuth(home, AuthOptions{TokenURL: "http://127.0.0.1:1"})
	if _, err := auth.Token(context.Background()); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("Token err = %v, want ErrNotSignedIn", err)
	}
	info, err := auth.Account()
	if err != nil {
		t.Fatalf("Account: %v", err)
	}
	if info.SignedIn {
		t.Errorf("API-key file reported as signed in")
	}
}

func TestAccountClaims(t *testing.T) {
	home := t.TempDir()
	access := tokenJWT(t, time.Now().Add(time.Hour), nil)
	id := fakeJWT(t, map[string]any{
		"email": "owner@example.com",
		authClaimKey: map[string]any{
			"chatgpt_plan_type":  "plus",
			"chatgpt_account_id": "acct-claim",
		},
	})
	writeAuthFile(t, home, chatgptAuth(id, access, "rt", ""))

	auth := NewAuth(home, AuthOptions{})
	info, err := auth.Account()
	if err != nil {
		t.Fatalf("Account: %v", err)
	}
	if !info.SignedIn {
		t.Fatalf("not signed in")
	}
	if info.Email != "owner@example.com" {
		t.Errorf("email = %q, want owner@example.com", info.Email)
	}
	if info.Plan != "plus" {
		t.Errorf("plan = %q, want plus", info.Plan)
	}
	if info.AccountID != "acct-claim" {
		t.Errorf("account = %q, want acct-claim", info.AccountID)
	}
}

func TestRefreshLockTimeout(t *testing.T) {
	home := t.TempDir()
	access := tokenJWT(t, time.Now().Add(-time.Minute), nil)
	id := fakeJWT(t, map[string]any{"email": "owner@example.com"})
	writeAuthFile(t, home, chatgptAuth(id, access, "rt", "acct-1"))

	held, err := os.OpenFile(filepath.Join(home, "auth.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open auth.lock: %v", err)
	}
	defer func() { _ = held.Close() }()
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatalf("flock auth.lock: %v", err)
	}
	defer func() { _ = syscall.Flock(int(held.Fd()), syscall.LOCK_UN) }()

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	defer srv.Close()

	auth := NewAuth(home, AuthOptions{TokenURL: srv.URL, LockWait: 50 * time.Millisecond})
	start := time.Now()
	_, err = auth.Token(context.Background())
	if err == nil {
		t.Fatalf("Token succeeded while auth.lock is held")
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Errorf("returned too soon: %v", elapsed)
	}
	if got := hits.Load(); got != 0 {
		t.Errorf("token server hit %d times, want 0", got)
	}
	assertNoSecrets(t, err, access, id, "rt")
}

func TestRefreshTransientErrorHidesTokens(t *testing.T) {
	home := t.TempDir()
	access := tokenJWT(t, time.Now().Add(-time.Minute), nil)
	refresh := "rt_secret_value"
	id := fakeJWT(t, map[string]any{"email": "owner@example.com"})
	writeAuthFile(t, home, chatgptAuth(id, access, refresh, "acct-1"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"boom","access_token":"` + access + `","refresh_token":"` + refresh + `"}`))
	}))
	defer srv.Close()

	auth := NewAuth(home, AuthOptions{TokenURL: srv.URL})
	_, err := auth.Token(context.Background())
	if err == nil {
		t.Fatalf("Token succeeded, want a transient error")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("error should carry the status: %v", err)
	}
	assertNoSecrets(t, err, access, id, refresh)
}
