package web

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
)

// Spec 88 REQ-WCX-004: the switch endpoint takes codex_account, hands the core
// the account's CODEX_HOME ("" for the built-in account) with agent "codex",
// and refuses a body that names zero or several accounts.
func TestWorkbenchSwitchAccountCodex(t *testing.T) {
	home := filepath.Join(t.TempDir(), "codex", "codex-work")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	config := routerTestConfig + "\n[providers.codex-work]\nkind = \"codex\"\nhome = \"" + home + "\"\n"
	s, _, _, cookie, csrf := newRouterTestServer(t, config)
	fake := newFakeWorkbench()
	fake.sessions = []workbench.Session{{ID: "p1", Command: []string{"/bin/zsh"}}}
	s.SetWorkbench(fake)
	post := func(body string) (int, string) {
		rr := workbenchRequest(s, http.MethodPost, "/v1/workbench/sessions/p1/switch-account", body, cookie, csrf)
		return rr.Code, rr.Body.String()
	}

	if code, body := post(`{"codex_account":"codex"}`); code != http.StatusOK {
		t.Fatalf("built-in switch = %d %s", code, body)
	}
	if last := fake.switches[len(fake.switches)-1]; last != (workbenchSwitchCall{id: "p1", agent: "codex"}) {
		t.Fatalf("built-in switch call = %+v", last)
	}

	if code, body := post(`{"codex_account":"codex-work"}`); code != http.StatusOK {
		t.Fatalf("account switch = %d %s", code, body)
	}
	if last := fake.switches[len(fake.switches)-1]; last != (workbenchSwitchCall{id: "p1", agent: "codex", configDir: home}) {
		t.Fatalf("account switch call = %+v, want home %q", last, home)
	}

	calls := len(fake.switches)
	for _, bad := range []string{
		`{"codex_account":"nope"}`,
		`{"codex_account":"codex-work","claude_account":"claude-code"}`,
		`{"agy_account":"antigravity","codex_account":"codex"}`,
		`{"claude_account":"claude-code","agy_account":"antigravity","codex_account":"codex"}`,
		`{}`,
	} {
		if code, body := post(bad); code != http.StatusBadRequest || !strings.Contains(body, "invalid_request") {
			t.Fatalf("switch %s = %d %s", bad, code, body)
		}
	}
	if len(fake.switches) != calls {
		t.Fatal("a refused body reached the core")
	}

	code, body := post(`{"codex_account":"nope"}`)
	if code != http.StatusBadRequest || !strings.Contains(body, "codex_account must be codex or a Codex account of the Router") {
		t.Fatalf("bad name = %d %s", code, body)
	}
}
