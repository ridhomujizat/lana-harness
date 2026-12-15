package workbench

import "testing"

func TestLaunchesCodex(t *testing.T) {
	tests := []struct {
		name    string
		command []string
		input   string
		want    bool
	}{
		{"input codex", nil, "codex", true},
		{"input codex resume", nil, "codex resume 019abc", true},
		{"input env quoted assignment", nil, "env CODEX_HOME='/path' codex", true},
		{"input assignment", nil, "CODEX_HOME=/x codex", true},
		{"input single quoted value with space", nil, "env CODEX_HOME='/a b' codex", true},
		{"input double quoted value with space", nil, `CODEX_HOME="/a b" codex resume`, true},
		{"input absolute path", nil, "/usr/local/bin/codex", true},
		{"input claude", nil, "claude", false},
		{"input codexx", nil, "codexx", false},
		{"input empty", nil, "", false},
		{"input echo codex", nil, "echo codex", false},
		{"input env codex-helper", nil, "env codex-helper", false},
		{"command codex", []string{"codex"}, "", true},
		{"command codex path", []string{"/opt/bin/codex"}, "", true},
		{"command claude", []string{"claude"}, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := launchesCodex(tt.command, tt.input); got != tt.want {
				t.Errorf("launchesCodex(%q, %q) = %v, want %v", tt.command, tt.input, got, tt.want)
			}
		})
	}
}
