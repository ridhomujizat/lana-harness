package agentdetect

import "testing"

func TestIdentifyDsh(t *testing.T) {
	jobs := []Job{
		{PGID: 100, Processes: []Process{{
			PID: 100, Name: "dsh", Argv0: "dsh", Argv: []string{"dsh", "--profile", "acp"},
		}}},
		{PGID: 100, Processes: []Process{{
			PID: 100, Name: "DeepSeek Harness", Argv0: "/Applications/DeepSeek Harness.app/Contents/MacOS/DeepSeek Harness",
			Argv: []string{"/Applications/DeepSeek Harness.app/Contents/MacOS/DeepSeek Harness", "--expose-internals"},
		}}},
		{PGID: 100, Processes: []Process{{
			PID: 100, Name: "lana", Argv0: "/usr/local/bin/lana",
			Argv: []string{"/usr/local/bin/lana", "workbench", "dsh", "--cwd", "/work", "--journal", "/tmp/j.jsonl"},
		}}},
		{PGID: 42, Processes: []Process{
			{PID: 42, Name: "zsh", Argv0: "zsh", Argv: []string{"zsh"}},
			{PID: 43, Name: "lana", Argv0: "lana", Argv: []string{"lana", "workbench", "dsh", "--cwd", "/work"}},
		}},
	}
	for i, job := range jobs {
		label, pid, ok := Identify(job)
		if !ok || label != "dsh" || pid <= 0 {
			t.Errorf("job %d: Identify = %q, %d, %v; want dsh", i, label, pid, ok)
		}
	}
	// Another workbench subcommand is not dsh.
	other := Job{PGID: 100, Processes: []Process{{
		PID: 100, Name: "lana", Argv0: "lana", Argv: []string{"lana", "workbench", "use", "."},
	}}}
	if label, _, ok := Identify(other); ok && label == "dsh" {
		t.Fatalf("Identify(lana workbench use) = %q, want not dsh", label)
	}
}

func TestDetectDshStates(t *testing.T) {
	blocked := Detect(agentDsh, Input{Screen: "Permission requested: bash\n  1. Allow once\n  2. Reject\n[dsh] permission wait\n"})
	if blocked.State != StateBlocked {
		t.Fatalf("permission screen state = %q, want blocked", blocked.State)
	}
	working := Detect(agentDsh, Input{Screen: "you> run tests\n[dsh] working\n"})
	if working.State != StateWorking {
		t.Fatalf("working screen state = %q, want working", working.State)
	}
	idle := Detect(agentDsh, Input{Screen: "assistant> done\n[dsh] > \n"})
	if idle.State != StateIdle {
		t.Fatalf("idle screen state = %q, want idle", idle.State)
	}
}
