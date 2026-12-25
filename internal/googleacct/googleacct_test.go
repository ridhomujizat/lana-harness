package googleacct

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type memSecrets struct {
	mu     sync.Mutex
	values map[string]string
}

func (m *memSecrets) Get(_ context.Context, name string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.values[name]
	return v, ok, nil
}

func (m *memSecrets) Set(_ context.Context, name, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.values[name] = value
	return nil
}

func (m *memSecrets) Delete(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.values, name)
	return nil
}

// fakeGoogle is Google's token and revoke endpoints.
type fakeGoogle struct {
	mu          sync.Mutex
	email       string
	scope       string
	refuse      bool // refresh answers invalid_grant
	refreshes   int
	revoked     []string
	lastRequest url.Values
}

func (f *fakeGoogle) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = r.ParseForm()
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/revoke" {
		f.revoked = append(f.revoked, r.Form.Get("token"))
		return
	}
	f.lastRequest = r.Form
	if r.Form.Get("grant_type") == "refresh_token" {
		f.refreshes++
		if f.refuse {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"leaky detail"}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"access_token":"access-%d","expires_in":3600,"token_type":"Bearer"}`, f.refreshes)
		return
	}
	claims, _ := json.Marshal(map[string]string{"email": f.email})
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": "first", "refresh_token": "refresh-" + f.email, "expires_in": 3600, "token_type": "Bearer",
		"scope": f.scope, "id_token": "h." + base64.RawURLEncoding.EncodeToString(claims) + ".s",
	})
}

const clientJSON = `{"installed":{"client_id":"cid","client_secret":"csecret"}}`

func setup(t *testing.T) (*Service, *fakeGoogle, *memSecrets, string) {
	t.Helper()
	fake := &fakeGoogle{email: "me@example.com", scope: strings.Join(allScopes(), " ")}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	home := t.TempDir()
	secrets := &memSecrets{values: map[string]string{}}
	s, err := New(home, secrets, Endpoints{Auth: server.URL + "/auth", Token: server.URL + "/token", Revoke: server.URL + "/revoke"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, fake, secrets, home
}

// signInWith plays the browser: it follows the redirect Google would send.
func signInWith(t *testing.T, s *Service, alias string, answer url.Values) string {
	t.Helper()
	raw, err := s.StartSignIn(context.Background(), alias)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := auth.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("access_type") != "offline" || strings.Contains(raw, "csecret") {
		t.Fatalf("auth url = %s", raw)
	}
	if answer.Get("state") == "" {
		answer.Set("state", q.Get("state"))
	}
	resp, err := http.Get(q.Get("redirect_uri") + "?" + answer.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return string(body)
}

func code(t *testing.T, err error) string {
	t.Helper()
	var known *Error
	if !errors.As(err, &known) {
		t.Fatalf("err = %v, want a coded error", err)
	}
	return known.Code
}

func TestSignInLinksAccountAndKeepsSecretsOutOfTheFile(t *testing.T) {
	s, fake, secrets, home := setup(t)
	ctx := context.Background()
	if err := s.Add(ctx, "pribadi", clientJSON); err != nil {
		t.Fatal(err)
	}
	if page := signInWith(t, s, "pribadi", url.Values{"code": {"abc"}}); !strings.Contains(page, "Signed in") {
		t.Fatalf("page = %q", page)
	}
	if fake.lastRequest.Get("code_verifier") == "" {
		t.Fatal("the exchange sent no PKCE verifier")
	}
	a, _ := s.Account("pribadi")
	if a.State != StateLinked || a.Email != "me@example.com" || a.Approval != ApprovalAsk {
		t.Fatalf("account = %+v", a)
	}
	for _, p := range Products {
		if !a.Has(p) {
			t.Fatalf("%s is not granted", p.ID)
		}
	}
	if secrets.values["google.pribadi.refresh_token"] != "refresh-me@example.com" {
		t.Fatalf("secrets = %v", secrets.values)
	}
	path := filepath.Join(home, FileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "refresh-") || strings.Contains(string(raw), "csecret") {
		t.Fatalf("the file holds a secret: %s", raw)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", info.Mode())
	}
	// A restart reads the same account.
	again, err := New(home, secrets, s.endpoints, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, ok := again.Account("pribadi"); !ok || b.State != StateLinked || b.Email != a.Email {
		t.Fatalf("after restart = %+v", b)
	}
}

func TestSignInRefusals(t *testing.T) {
	s, fake, secrets, _ := setup(t)
	ctx := context.Background()
	for _, alias := range []string{"satu", "dua"} {
		if err := s.Add(ctx, alias, clientJSON); err != nil {
			t.Fatal(err)
		}
	}
	// A wrong state is not the redirect of this sign-in, and does not end it.
	signInWith(t, s, "satu", url.Values{"code": {"x"}, "state": {"wrong"}})
	if a, _ := s.Account("satu"); a.State != StateNew || !s.SigningIn("satu") {
		t.Fatalf("a wrong state changed the account: %+v", a)
	}
	signInWith(t, s, "satu", url.Values{"error": {"access_denied"}})
	if a, _ := s.Account("satu"); a.State != StateNew || a.Error == "" || s.SigningIn("satu") {
		t.Fatalf("denied consent: %+v", a)
	}
	signInWith(t, s, "satu", url.Values{"code": {"x"}})
	// The same mailbox under a second name.
	signInWith(t, s, "dua", url.Values{"code": {"x"}})
	if a, _ := s.Account("dua"); a.State != StateNew || !strings.Contains(a.Error, "satu") {
		t.Fatalf("duplicate mailbox: %+v", a)
	}
	// A name never moves to another mailbox.
	fake.mu.Lock()
	fake.email = "other@example.com"
	fake.mu.Unlock()
	signInWith(t, s, "satu", url.Values{"code": {"x"}})
	if a, _ := s.Account("satu"); a.Email != "me@example.com" || a.Error == "" {
		t.Fatalf("mailbox moved: %+v", a)
	}
	if secrets.values["google.satu.refresh_token"] != "refresh-me@example.com" {
		t.Fatal("the token of the other mailbox was saved")
	}
}

func TestPartialConsentOffersOnlyGrantedProducts(t *testing.T) {
	s, fake, _, _ := setup(t)
	fake.scope = "openid " + scopePrefix + "gmail.modify"
	if err := s.Add(context.Background(), "pribadi", clientJSON); err != nil {
		t.Fatal(err)
	}
	signInWith(t, s, "pribadi", url.Values{"code": {"x"}})
	a, _ := s.Account("pribadi")
	for _, p := range Products {
		if a.Has(p) != (p.ID == "gmail") {
			t.Fatalf("Has(%s) = %v", p.ID, a.Has(p))
		}
	}
}

func TestTokenRefreshAndExpiry(t *testing.T) {
	s, fake, _, _ := setup(t)
	if err := s.Add(context.Background(), "pribadi", clientJSON); err != nil {
		t.Fatal(err)
	}
	signInWith(t, s, "pribadi", url.Values{"code": {"x"}})

	var got []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
	}))
	defer api.Close()
	client := s.HTTPClient("pribadi")
	for range 2 {
		resp, err := client.Get(api.URL)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	if len(got) != 2 || got[0] != "Bearer access-1" || got[1] != "Bearer access-1" {
		t.Fatalf("authorization = %v", got)
	}

	// Google ends the sign-in: the account asks for a new one, and the error
	// does not repeat Google's answer.
	fake.mu.Lock()
	fake.refuse = true
	fake.mu.Unlock()
	fresh, err := New(filepath.Dir(s.path), s.secrets, s.endpoints, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fresh.HTTPClient("pribadi").Get(api.URL)
	if !errors.Is(err, ErrNeedsReauth) || strings.Contains(err.Error(), "leaky") {
		t.Fatalf("err = %v", err)
	}
	if a, _ := fresh.Account("pribadi"); a.State != StateNeedsReauth {
		t.Fatalf("state = %s", a.State)
	}
}

func TestAddValidatesAndRemoveForgets(t *testing.T) {
	s, fake, secrets, _ := setup(t)
	ctx := context.Background()
	for alias, want := range map[string]string{"Pribadi": "invalid_alias", "a_b": "invalid_alias", "": "invalid_alias", strings.Repeat("a", 16): "invalid_alias"} {
		if got := code(t, s.Add(ctx, alias, clientJSON)); got != want {
			t.Errorf("alias %q: %s", alias, got)
		}
	}
	for _, raw := range []string{"", "x", `{}`, `{"web":{"client_id":"a"}}`, `{"installed":{"client_id":"a"}}`} {
		if got := code(t, s.Add(ctx, "ok", raw)); got != "invalid_client" {
			t.Errorf("client %q: %s", raw, got)
		}
	}
	if err := s.Add(ctx, "ok", clientJSON); err != nil {
		t.Fatal(err)
	}
	if got := code(t, s.Add(ctx, "ok", clientJSON)); got != "exists" {
		t.Fatal(got)
	}
	if got := code(t, s.SetApproval("ok", "never")); got != "invalid_approval" {
		t.Fatal(got)
	}
	if err := s.SetApproval("ok", ApprovalAuto); err != nil {
		t.Fatal(err)
	}
	signInWith(t, s, "ok", url.Values{"code": {"x"}})
	revoked, err := s.Remove(ctx, "ok")
	if err != nil || !revoked {
		t.Fatalf("Remove = %v, %v", revoked, err)
	}
	if len(secrets.values) != 0 || len(s.Accounts()) != 0 || len(fake.revoked) != 1 {
		t.Fatalf("left: %v %v %v", secrets.values, s.Accounts(), fake.revoked)
	}
}

// Every tool name must fit the 64 characters a model accepts, or two tools
// could be cut to the same name.
func TestLongestAliasFitsTheToolNameLimit(t *testing.T) {
	const longest = "copy_sheet_to_another_spreadsheet"
	for _, p := range Products {
		name := "mcp__" + ServerName(p, strings.Repeat("a", 15)) + "__" + longest
		if len(name) > 64 {
			t.Errorf("%s: %d", name, len(name))
		}
	}
}

// The calendar shares the sign-in of the account (spec 35).
func TestCalendarSharesTheSignIn(t *testing.T) {
	s, fake, _, _ := setup(t)
	if exists, ready := s.CalendarAccess("pribadi"); exists || ready {
		t.Fatal("an unknown account has access")
	}
	if _, err := s.AccessToken("pribadi", ""); !errors.Is(err, ErrNeedsReauth) {
		t.Fatalf("token of an unknown account: %v", err)
	}
	if err := s.Add(context.Background(), "pribadi", clientJSON); err != nil {
		t.Fatal(err)
	}
	if exists, ready := s.CalendarAccess("pribadi"); !exists || ready {
		t.Fatalf("before the sign-in: %v %v", exists, ready)
	}
	fake.mu.Lock()
	all := fake.scope
	fake.scope = strings.ReplaceAll(all, CalendarScope, "")
	fake.mu.Unlock()
	signInWith(t, s, "pribadi", url.Values{"code": {"c"}})
	if _, ready := s.CalendarAccess("pribadi"); ready {
		t.Fatal("ready without the calendar scope")
	}
	fake.mu.Lock()
	fake.scope = all
	fake.mu.Unlock()
	signInWith(t, s, "pribadi", url.Values{"code": {"c"}})
	if _, ready := s.CalendarAccess("pribadi"); !ready {
		t.Fatal("not ready with the calendar scope")
	}

	first, err := s.AccessToken("pribadi", "")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := s.AccessToken("pribadi", ""); err != nil || again != first {
		t.Fatalf("second token = %q %v, want the cached one", again, err)
	}
	next, err := s.AccessToken("pribadi", first)
	if err != nil || next == first {
		t.Fatalf("token after a refusal = %q %v", next, err)
	}
	// A late report about the old token does not throw the new one away.
	if again, err := s.AccessToken("pribadi", first); err != nil || again != next {
		t.Fatalf("token after a late report = %q %v", again, err)
	}
	fake.mu.Lock()
	fake.refuse = true
	fake.mu.Unlock()
	if _, err := s.AccessToken("pribadi", next); !errors.Is(err, ErrNeedsReauth) {
		t.Fatalf("token after a revoke: %v", err)
	}
	if exists, ready := s.CalendarAccess("pribadi"); !exists || ready {
		t.Fatalf("after a revoke: %v %v", exists, ready)
	}
}
