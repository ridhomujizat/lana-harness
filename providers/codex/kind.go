package codex

import (
	"os"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/llmcall"
	"github.com/ridhomujizat/lana-harness/router"
)

// Kind is the router kind this package registers (REQ-CDX-001). It is the
// provider kind of a ChatGPT (Codex) account.
const Kind = core.CodexKind

// defaultBaseURL is the ChatGPT backend (wire facts). The base URL is not a
// config key: only a test hook or LANA_CODEX_BASE_URL may replace it.
const defaultBaseURL = "https://chatgpt.com/backend-api"

const (
	// defaultResponseHeaderTimeout is the provider [timeout] default: the
	// wait for the response headers, not a total request limit.
	defaultResponseHeaderTimeout = 300 * time.Second
	// defaultStreamIdleTimeout is the [stream_idle_timeout] default: the
	// longest gap between two body reads before the stream is cut.
	defaultStreamIdleTimeout = 120 * time.Second
)

// testBaseURL and testTokenURL override the backend and refresh endpoint in
// tests. Production never sets them.
var (
	testBaseURL  string
	testTokenURL string
)

// baseURL resolves the Codex backend URL. LANA_CODEX_BASE_URL exists for
// tests only; it is not a config key (REQ-CDX-004).
func baseURL() string {
	if testBaseURL != "" {
		return strings.TrimRight(testBaseURL, "/")
	}
	if value := strings.TrimSpace(os.Getenv("LANA_CODEX_BASE_URL")); value != "" {
		return strings.TrimRight(value, "/")
	}
	return defaultBaseURL
}

func init() {
	router.RegisterKind(Kind, newKindAdapter)
}

// newKindAdapter is the router factory of the codex kind (REQ-CDX-001). The
// account home is the Codex CODEX_HOME: $CODEX_HOME or ~/.codex for the
// built-in account, else the configured folder.
func newKindAdapter(name string, provider core.ProviderConfig, deps router.Deps) (router.Adapter, error) {
	home := llmcall.CodexHomeDir("", name, provider)
	return NewAdapter(name, Config{
		Home:              home,
		Timeout:           provider.Timeout,
		StreamIdleTimeout: provider.StreamIdleTimeout,
		HTTPClient:        deps.HTTP,
		Limits:            deps.Limits,
	})
}

var (
	_ router.Adapter        = (*Adapter)(nil)
	_ router.BalanceFetcher = (*Adapter)(nil)
)
