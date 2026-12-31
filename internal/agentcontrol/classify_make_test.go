package agentcontrol

import (
	"testing"

	"github.com/ridhomujizat/lana-harness/tools/permission"
)

func TestClassifyMakeTargetsExplicitList(t *testing.T) {
	folder := t.TempDir()
	classifier := Classifier{Home: t.TempDir(), Hardline: HardlineFunc(permission.MatchHardline)}
	ask := func(command string) ClassifyAsk {
		return ClassifyAsk{Kind: AskKindPermission, Command: command}
	}

	light := []string{
		"make test",
		"make tests",
		"make build",
		"make lint",
		"make fmt",
		"make format",
		"make check",
		"make vet",
		"make verify",
		"make unit",
	}
	for _, command := range light {
		res := classifier.Detailed(ask(command), folder, "claude-code")
		if res.Class != ClassLight {
			t.Fatalf("%q => class=%q outside=%v reason=%q; want light", command, res.Class, res.Outside, res.Reason)
		}
	}

	heavy := []string{
		"make build-push",
		"make build-and-deploy",
		"make test-and-publish",
		"make build-all",
		"make test:unit",
		"make test_extra",
		"make release",
		"make deploy",
		"make publish",
		"make clean",
		"make install",
	}
	for _, command := range heavy {
		res := classifier.Detailed(ask(command), folder, "claude-code")
		if res.Class != ClassHeavy {
			t.Fatalf("%q => class=%q outside=%v reason=%q; want heavy", command, res.Class, res.Outside, res.Reason)
		}
	}
}
