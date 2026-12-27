package agenthook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskSkillInstallUpdateRemove(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "skills", "lana-task", "SKILL.md")

	if ok, err := TaskSkillInstalled(dir); ok || err != nil {
		t.Fatalf("empty folder: installed %v, %v", ok, err)
	}
	if changed, err := InstallTaskSkill(dir); !changed || err != nil {
		t.Fatalf("first install: %v, %v", changed, err)
	}
	if changed, err := InstallTaskSkill(dir); changed || err != nil {
		t.Fatalf("second install: %v, %v", changed, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.HasPrefix(string(raw), "---\nname: lana-task\n") || !strings.Contains(string(raw), "disable-model-invocation: true") {
		t.Fatalf("skill = %q, %v", raw, err)
	}

	// An older text of Lana's is not current, and is updated.
	if err := os.WriteFile(path, []byte("old\n"+taskSkillMarker), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, _ := TaskSkillInstalled(dir); ok {
		t.Fatal("an old skill counts as current")
	}
	if changed, err := InstallTaskSkill(dir); !changed || err != nil {
		t.Fatalf("update: %v, %v", changed, err)
	}

	if changed, err := RemoveTaskSkill(dir); !changed || err != nil {
		t.Fatalf("remove: %v, %v", changed, err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("the skill folder is still there: %v", err)
	}
	if changed, err := RemoveTaskSkill(dir); changed || err != nil {
		t.Fatalf("second remove: %v, %v", changed, err)
	}
}

func TestTaskSkillKeepsOwnersOwn(t *testing.T) {
	dir := t.TempDir()
	path := taskSkillPath(dir)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := InstallTaskSkill(dir); changed || err != nil {
		t.Fatalf("install: %v, %v", changed, err)
	}
	if ok, err := TaskSkillInstalled(dir); !ok || err != nil {
		t.Fatalf("installed: %v, %v", ok, err)
	}
	if changed, err := RemoveTaskSkill(dir); changed || err != nil {
		t.Fatalf("remove: %v, %v", changed, err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "mine" {
		t.Fatalf("the owner's skill changed: %q", raw)
	}
}
