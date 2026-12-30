package secretlike

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactToolResults(t *testing.T) {
	const metadata = "{\"token\":null,\"secret\":false,\"password\":{},\"api_key\":[]}"
	if Redact(metadata) != metadata {
		t.Fatal("redaction broke JSON metadata")
	}
	for _, raw := range []string{"headers = { Authorization = \"Bearer synthetic-private-value\" }", "mcp_token = 'synthetic-private-value'", "API_KEY=synthetic-private-value", "{\"Authorization\":\"Bearer synthetic-private-value\"}", "{\"X-API-Key\":\"synthetic-private-value\"}"} {
		for _, v := range []string{raw, string(mustJSON(raw))} {
			out := Redact(v)
			if strings.Contains(out, "synthetic-private-value") || Redact(out) != out || json.Valid([]byte(v)) && !json.Valid([]byte(out)) {
				t.Errorf("unsafe output %s", out)
			}
		}
	}
}
func mustJSON(v string) []byte { b, _ := json.Marshal(v); return b }
