package orchestration

import (
	"bytes"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLanaTakesThePictureOfAPage(t *testing.T) {
	if findBrowser() == "" {
		t.Skip("no browser")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	reached := make(chan struct{}, 1)
	go func() {
		if c, err := ln.Accept(); err == nil {
			_ = c.Close()
			reached <- struct{}{}
		}
	}()
	work := t.TempDir()
	page := `<body style="margin:0;background:#fff"><img src="http://` + ln.Addr().String() + `/x.png"><div id=a style="height:1500px"></div></body>`
	if err := os.WriteFile(filepath.Join(work, "index.html"), []byte(page), 0o600); err != nil {
		t.Fatal(err)
	}
	es := newEvidenceStore(t.TempDir())
	b := es.batch(Scope{Kind: ScopeProject, ProjectID: "p"}, "task_1", "page", "att_1")
	inbox := es.inbox("att_1")
	if err := privateDir(inbox); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"good.shot.json":    `{"page":"index.html","caption":"Filled in","width":400,"height":300,"script":"document.getElementById('a').style.background='rgb(255,0,0)'"}`,
		"outside.shot.json": `{"page":"../../etc/hosts"}`,
		"broken.shot.json":  `{"page":"index.html","script":"nope()"}`,
	} {
		if err := os.WriteFile(filepath.Join(inbox, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b.collect(nil, work, work)
	if len(b.Items) != 1 || b.Items[0].Kind != "image" || b.Items[0].Title != "Filled in" {
		t.Fatalf("items %+v, errors %v", b.Items, b.Errors)
	}
	errs := strings.Join(b.Errors, "\n")
	if len(b.Errors) != 2 || !strings.Contains(errs, "etc/hosts") || !strings.Contains(errs, "nope is not defined") {
		t.Fatalf("errors = %v", b.Errors)
	}
	f, err := es.open("task_1", b.Items[0])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var raw bytes.Buffer
	if _, err := raw.ReadFrom(f); err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(&raw)
	if err != nil {
		t.Fatal(err)
	}
	if s := img.Bounds().Size(); s.X != 800 || s.Y < 3000 {
		t.Fatalf("size = %v", s)
	}
	if r, g, _, _ := img.At(400, 2000).RGBA(); r>>8 < 200 || g>>8 > 60 {
		t.Fatalf("the script did not run before the picture: %d %d", r>>8, g>>8)
	}
	select {
	case <-reached:
		t.Fatal("the page reached the network")
	default:
	}
}
