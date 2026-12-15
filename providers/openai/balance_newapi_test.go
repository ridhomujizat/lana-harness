package openai

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/ridhomujizat/lana-harness/router"
)

const newAPIUsage = `{"code":true,"data":{"expires_at":0,"model_limits":{},"model_limits_enabled":false,
	"name":"yuhuuu","object":"token_usage","total_available":-188911,"total_granted":0,
	"total_used":188911,"unlimited_quota":true,
	"user_quota":{"total_available":2311089,"total_used":188911}},"message":"ok"}`

const newAPIStatus = `{"success":true,"data":{"quota_per_unit":500000,"quota_display_type":"USD"}}`

// newAPIRoute is one answer of the fake gateway. A zero status is 200.
type newAPIRoute struct {
	status int
	body   string
}

// newAPIServer serves the routes by path and counts the requests. A path
// without a route answers 404.
type newAPIServer struct {
	*httptest.Server
	mu   sync.Mutex
	hits map[string]int
	auth []string
}

func newAPIHost(t *testing.T, routes map[string]newAPIRoute) *newAPIServer {
	t.Helper()
	s := &newAPIServer{hits: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.hits[r.URL.Path]++
		s.auth = append(s.auth, r.Header.Get("Authorization"))
		s.mu.Unlock()
		route, ok := routes[r.URL.Path]
		if !ok {
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
			return
		}
		status := route.status
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(route.body))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *newAPIServer) hitsOf(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[path]
}

func (s *newAPIServer) authHeaders() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.auth...)
}

// newAPIAdapter builds a compat adapter whose base_url carries a path, so
// the balance requests prove the origin is stripped.
func newAPIAdapter(t *testing.T, s *newAPIServer) *Adapter {
	t.Helper()
	adapter, err := NewAdapter("compat", Config{Kind: kindCompat, BaseURL: s.URL + "/v1", APIKeyEnv: "C_KEY"}, mapSecrets{"C_KEY": "sk-c"})
	if err != nil {
		t.Fatal(err)
	}
	return adapter
}

func fetchNewAPI(t *testing.T, adapter *Adapter) (router.LimitUpdate, error) {
	t.Helper()
	return balanceAdapter{adapter}.FetchBalance(context.Background())
}

// A new-api gateway reports the user quota converted with quota_per_unit.
func TestNewAPIBalance(t *testing.T) {
	s := newAPIHost(t, map[string]newAPIRoute{
		"/api/usage/token/": {body: newAPIUsage},
		"/api/status":       {body: newAPIStatus},
	})
	u, err := fetchNewAPI(t, newAPIAdapter(t, s))
	if err != nil {
		t.Fatal(err)
	}
	if u.Balance == nil || u.Balance.Currency != "USD" || u.Balance.Granted != 0 || u.Balance.ToppedUp != 0 {
		t.Fatalf("balance=%+v", u.Balance)
	}
	if math.Abs(u.Balance.Total-4.622178) > 1e-6 {
		t.Fatalf("total=%v", u.Balance.Total)
	}
	if got, want := s.hitsOf("/api/usage/token/"), 1; got != want {
		t.Fatalf("usage hits=%d want %d", got, want)
	}
	if got, want := s.hitsOf("/api/status"), 1; got != want {
		t.Fatalf("status hits=%d want %d", got, want)
	}
	for _, auth := range s.authHeaders() {
		if auth != "Bearer sk-c" {
			t.Fatalf("auth=%q", auth)
		}
	}
}

// A host without a working /api/status falls back to 500000 quota units per
// USD.
func TestNewAPIBalanceDefaultQuotaPerUnit(t *testing.T) {
	s := newAPIHost(t, map[string]newAPIRoute{
		"/api/usage/token/": {body: newAPIUsage},
		"/api/status":       {status: http.StatusInternalServerError},
	})
	u, err := fetchNewAPI(t, newAPIAdapter(t, s))
	if err != nil {
		t.Fatal(err)
	}
	if u.Balance == nil || math.Abs(u.Balance.Total-4.622178) > 1e-6 {
		t.Fatalf("balance=%+v", u.Balance)
	}
}

// Without user_quota the token's own total_available is the balance.
func TestNewAPIBalanceTokenQuota(t *testing.T) {
	s := newAPIHost(t, map[string]newAPIRoute{
		"/api/usage/token/": {body: `{"code":true,"data":{"total_available":1000000,"unlimited_quota":false}}`},
		"/api/status":       {body: newAPIStatus},
	})
	u, err := fetchNewAPI(t, newAPIAdapter(t, s))
	if err != nil {
		t.Fatal(err)
	}
	if u.Balance == nil || u.Balance.Total != 2 {
		t.Fatalf("balance=%+v", u.Balance)
	}
}

// A host without the usage endpoint reports nothing.
func TestNewAPIBalanceNotFound(t *testing.T) {
	for name, status := range map[string]int{"404": http.StatusNotFound, "405": http.StatusMethodNotAllowed} {
		t.Run(name, func(t *testing.T) {
			s := newAPIHost(t, map[string]newAPIRoute{
				"/api/usage/token/": {status: status},
				"/api/status":       {body: newAPIStatus},
			})
			if _, err := fetchNewAPI(t, newAPIAdapter(t, s)); !errors.Is(err, router.ErrNotSupported) {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

// A 200 answer that is not new-api JSON reports nothing.
func TestNewAPIBalanceNotJSON(t *testing.T) {
	for name, body := range map[string]string{
		"garbage":    `<html>hello</html>`,
		"no data":    `{"code":true}`,
		"code false": `{"code":false,"data":{"total_available":1}}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newAPIHost(t, map[string]newAPIRoute{
				"/api/usage/token/": {body: body},
				"/api/status":       {body: newAPIStatus},
			})
			if _, err := fetchNewAPI(t, newAPIAdapter(t, s)); !errors.Is(err, router.ErrNotSupported) {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

// A negative available quota is reported as zero.
func TestNewAPIBalanceNegative(t *testing.T) {
	s := newAPIHost(t, map[string]newAPIRoute{
		"/api/usage/token/": {body: `{"code":true,"data":{"total_available":-188911,"unlimited_quota":false}}`},
		"/api/status":       {body: newAPIStatus},
	})
	u, err := fetchNewAPI(t, newAPIAdapter(t, s))
	if err != nil {
		t.Fatal(err)
	}
	if u.Balance == nil || u.Balance.Total != 0 {
		t.Fatalf("balance=%+v", u.Balance)
	}
}

// quota_per_unit is cached: a second refresh makes no /api/status call.
func TestNewAPIBalanceCachesQuotaPerUnit(t *testing.T) {
	s := newAPIHost(t, map[string]newAPIRoute{
		"/api/usage/token/": {body: newAPIUsage},
		"/api/status":       {body: newAPIStatus},
	})
	adapter := newAPIAdapter(t, s)
	for range 2 {
		u, err := fetchNewAPI(t, adapter)
		if err != nil {
			t.Fatal(err)
		}
		if u.Balance == nil || math.Abs(u.Balance.Total-4.622178) > 1e-6 {
			t.Fatalf("balance=%+v", u.Balance)
		}
	}
	if got := s.hitsOf("/api/status"); got != 1 {
		t.Fatalf("status hits=%d", got)
	}
	if got := s.hitsOf("/api/usage/token/"); got != 2 {
		t.Fatalf("usage hits=%d", got)
	}
}

// A 5xx is a normal error, not "not supported".
func TestNewAPIBalanceServerError(t *testing.T) {
	s := newAPIHost(t, map[string]newAPIRoute{
		"/api/usage/token/": {status: http.StatusInternalServerError},
		"/api/status":       {body: newAPIStatus},
	})
	_, err := fetchNewAPI(t, newAPIAdapter(t, s))
	if err == nil || errors.Is(err, router.ErrNotSupported) {
		t.Fatalf("err=%v", err)
	}
}
