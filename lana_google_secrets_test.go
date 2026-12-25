package lana

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Google accounts keep their secrets in <home>/secrets.env under env names,
// read live so a new refresh token needs no restart (spec 98).
func TestGoogleSecretsFile(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	s := newGoogleSecrets(home)
	if _, ok, err := s.Get(ctx, "google.personal.refresh_token"); ok || err != nil {
		t.Fatalf("empty get ok=%v err=%v", ok, err)
	}
	if err := s.Set(ctx, "google.personal.refresh_token", "1//tok-en"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(home, "secrets.env"))
	if err != nil || !strings.Contains(string(data), "GOOGLE_PERSONAL_REFRESH_TOKEN=1//tok-en") {
		t.Fatalf("secrets.env %q %v", data, err)
	}
	if v, ok, err := s.Get(ctx, "google.personal.refresh_token"); !ok || err != nil || v != "1//tok-en" {
		t.Fatalf("get %q %v %v", v, ok, err)
	}
	if err := s.Delete(ctx, "google.personal.refresh_token"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, "google.personal.refresh_token"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
	if _, ok, _ := s.Get(ctx, "google.personal.refresh_token"); ok {
		t.Fatal("deleted secret still set")
	}

	mem := newGoogleSecrets("")
	if err := mem.Set(ctx, "google.personal.client_secret", "cid"); err != nil {
		t.Fatal(err)
	}
	if v, ok, _ := mem.Get(ctx, "google.personal.client_secret"); !ok || v != "cid" {
		t.Fatalf("memory get %q %v", v, ok)
	}
}
