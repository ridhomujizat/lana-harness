package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/internal/avatar"
)

func TestDuplicateAgentSelections(t *testing.T) {
	s, store, cookie, csrf := newT016AgentsServer(t, t016AgentsConfig+`
[agents.bima]
display_name = "Bima"
model = "mock/special"
permission = "trust"
skill_write = "direct"
skills = ["global"]
title = "Analyst"
description = "Weekly reports"
memory_capture = false
`)
	src := agenthome.Paths(store.home, "bima")
	doc, err := json.Marshal(avatar.DefaultFor("bima", "brand"))
	if err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{
		src.Agent:  "You are Bima, an analyst. Discuss reports with Bima.",
		src.Job:    "Report on Fridays.",
		src.Memory: "The user prefers charts.",
		src.Avatar: string(doc),
	} {
		if err := agenthome.WriteFile(path, text); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := agenthome.WriteSkill(store.home, "bima", "report", "Prepare a report", "Use data."); err != nil {
		t.Fatal(err)
	}
	if err := agenthome.ProposeSkill(store.home, "bima", "draft", "Draft", "Write", agenthome.SkillProposalMeta{}); err != nil {
		t.Fatal(err)
	}
	ref := func(name string) string {
		return filepath.Join(agenthome.AgentSkillsDir(store.home, name), "report", "refs", "note")
	}
	if err := agenthome.WriteFile(ref("bima"), "Original data"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(src.Memory, filepath.Join(filepath.Dir(ref("bima")), "link")); err != nil {
		t.Fatal(err)
	}
	duplicate := func(body string) {
		t.Helper()
		rr := serveAuth(s, settingsRequest(http.MethodPost, "/v1/agents/bima/duplicate", body, cookie, csrf))
		if rr.Code != http.StatusCreated {
			t.Fatalf("duplicate %d: %s", rr.Code, rr.Body.String())
		}
	}
	check := func(path, want string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil || strings.TrimSpace(string(data)) != want {
			t.Fatalf("%s = %q, %v, want %q", path, data, err, want)
		}
	}
	absent := func(paths ...string) {
		t.Helper()
		for _, path := range paths {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatalf("unexpected copy at %s: %v", path, err)
			}
		}
	}

	duplicate(`{"name":"bima-2","display_name":"Bima 2","copy":["instructions","job","settings","skills"],"folder":"separate"}`)
	dst := agenthome.Paths(store.home, "bima-2")
	check(dst.Agent, "You are Bima 2, an analyst. Discuss reports with Bima.")
	check(dst.Job, "Report on Fridays.")
	check(ref("bima-2"), "Original data")
	absent(dst.Memory, dst.Avatar, agenthome.AgentProposedSkillsDir(store.home, "bima-2"), filepath.Join(filepath.Dir(ref("bima-2")), "link"))
	table := t016ReadAgentTables(t, store.path)["bima-2"]
	if table["skill_write"] != "direct" || table["memory_capture"] != false || table["workspace"] != nil || table["title"] != "Analyst" || table["permission"] != "trust" || table["skills"] == nil {
		t.Fatalf("copied settings: %v", table)
	}
	if skills, bad := agenthome.ReadSkills(agenthome.AgentSkillsDir(store.home, "bima-2"), "agent"); len(skills) != 1 || len(bad) != 0 {
		t.Fatalf("copied skills: %v %v", skills, bad)
	}

	duplicate(`{"name":"arjuna","copy":["memory","avatar"],"folder":"shared"}`)
	other := agenthome.Paths(store.home, "arjuna")
	check(other.Memory, "The user prefers charts.")
	check(other.Avatar, string(doc))
	absent(other.Job, agenthome.AgentSkillsDir(store.home, "arjuna"))
	tpl, _ := agenthome.LookupTemplate("assistant")
	want, _ := tpl.Persona("arjuna")
	check(other.Agent, strings.TrimSpace(want))
	table = t016ReadAgentTables(t, store.path)["arjuna"]
	if table["workspace"] != filepath.Join(store.home, "workspaces", "bima") || table["model"] != "coder" || table["permission"] != "ask" || table["display_name"] != nil || table["skill_write"] != nil || table["skills"] != nil || table["title"] != nil || table["description"] != nil {
		t.Fatalf("reset settings: %v", table)
	}
	if err := os.WriteFile(other.Memory, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ref("bima-2"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	check(src.Memory, "The user prefers charts.")
	check(ref("bima"), "Original data")
	check(src.Agent, "You are Bima, an analyst. Discuss reports with Bima.")
}

func TestDuplicateAgentFolderAndValidation(t *testing.T) {
	s, store, cookie, csrf := newT016AgentsServer(t, t016AgentsConfig)
	post := func(body string, status int) {
		t.Helper()
		rr := serveAuth(s, settingsRequest(http.MethodPost, "/v1/agents/coder/duplicate", body, cookie, csrf))
		if rr.Code != status {
			t.Fatalf("duplicate %s = %d: %s", body, rr.Code, rr.Body.String())
		}
	}
	for _, body := range []string{
		`{"name":"copy","copy":["unknown"]}`,
		`{"name":"copy","copy":null}`,
		`{"name":"copy","copy":"memory"}`,
		`{"name":"copy","folder":"other"}`,
	} {
		post(body, http.StatusUnprocessableEntity)
	}
	post(`{"name":"copy","copy":["settings"]}`, http.StatusCreated)
	post(`{"name":"shared","copy":[],"folder":"shared"}`, http.StatusCreated)
	tables := t016ReadAgentTables(t, store.path)
	if tables["copy"]["workspace"] != nil || tables["shared"]["workspace"] != "/tmp/coder" {
		t.Fatalf("duplicate workspaces: %v", tables)
	}
	if err := os.MkdirAll(agenthome.Paths(store.home, "coder").Memory, 0700); err != nil {
		t.Fatal(err)
	}
	post(`{"name":"failed","copy":["memory"]}`, http.StatusInternalServerError)
	if _, err := os.Stat(agenthome.Paths(store.home, "failed").Dir); !os.IsNotExist(err) || t016ReadAgentTables(t, store.path)["failed"] != nil {
		t.Fatal("failed copy left partial agent")
	}
}
