package orchestration

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// noise is content that Git cannot make smaller.
func noise(n int) string {
	b := make([]byte, n)
	r := rand.New(rand.NewPCG(1, 2))
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return string(b)
}

func TestLargeCopiesGoOnAfterABreak(t *testing.T) {
	const size = 1 << 20
	repo := initTempGitRepo(t)
	input, output := noise(size), noise(size)[1:]
	putFile(t, filepath.Join(repo, "input.bin"), input)
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-qm", "input")
	l := newLinkedRun(t, repo, func(wt string, _ ExecutionRequest) {
		if readFile(t, filepath.Join(wt, "input.bin")) != input {
			t.Error("the input changed on its way")
		}
		putFile(t, filepath.Join(wt, "output.bin"), output)
	})
	l.links.cutSends.Store(3)
	l.links.cutBody.Store(true)
	task := l.settle(l.create(nil))
	l.wantDone(task, resultInProject)
	if readFile(t, filepath.Join(repo, "output.bin")) != output {
		t.Fatal("the result changed on its way")
	}
	// Every byte goes over the link once, although it broke four times.
	for name, n := range map[string]int64{"there": l.links.sent.Load(), "back": l.links.got.Load()} {
		if n < size || n > size+size/8 {
			t.Errorf("%d bytes went %s for a file of %d", n, name, size)
		}
	}
	l.wantClean()
	for _, suffix := range []string{partSuffix, bundleSuffix} {
		if left, _ := filepath.Glob(filepath.Join(l.there.Remote().linkedRoot(), "*", "*", "*"+suffix)); len(left) != 0 {
			t.Errorf("left behind: %v", left)
		}
	}
}

func TestProofGoesOnAfterABreak(t *testing.T) {
	l := newLinkedRun(t, initTempGitRepo(t), func(string, ExecutionRequest) {})
	path := filepath.Join(t.TempDir(), "proof")
	body := noise(1000)
	putFile(t, path, body)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	l.links.cutSends.Store(1)
	link := &linkedLaptop{svc: l.svc, scope: l.scope, att: Attempt{ID: "att_1", DeviceID: "there"}}
	var offsets []int64
	err = link.sendPart(t.Context(), l.links, "p", f, func(p FilePart, r io.Reader) error {
		offsets = append(offsets, p.Offset)
		return l.links.SendProof(t.Context(), "there", ProofFile{Project: "p", Attempt: "att_1", ID: "ev_1", Part: p}, r)
	})
	if err != nil || len(offsets) != 2 || offsets[1] != 500 {
		t.Fatalf("offsets %v, %v", offsets, err)
	}
	area, _ := l.there.Remote().linkedArea("here", "p")
	if readFile(t, filepath.Join(area, "att_1"+proofSuffix, "ev_1")) != body {
		t.Fatal("the proof changed on its way")
	}
}

func TestReceivedPartsTrustNothing(t *testing.T) {
	l := newLinkedRun(t, initTempGitRepo(t), func(string, ExecutionRequest) {})
	r := l.there.Remote()
	good := FilePart{Size: 5, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte("proof")))}
	put := func(p FilePart, body string) error {
		return r.ImportProof(t.Context(), "here", ProofFile{Project: "p", Attempt: "att_1", ID: "ev_1", Part: p}, true, strings.NewReader(body))
	}
	size := func(peer, attempt, digest string, allow bool) (int64, error) {
		return r.ReceivedPart(t.Context(), peer, "p", attempt, digest, allow)
	}
	if err := put(good, "pro"); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("half a file: %v", err)
	}
	if n, err := size("here", "att_1", good.Digest, true); n != 3 || err != nil {
		t.Fatalf("%d bytes, %v", n, err)
	}
	if n, _ := size("other", "att_1", good.Digest, true); n != 0 {
		t.Error("another laptop sees the part")
	}
	for name, call := range map[string]func() (int64, error){
		"off":     func() (int64, error) { return size("here", "att_1", good.Digest, false) },
		"attempt": func() (int64, error) { return size("here", "../x", good.Digest, true) },
		"digest":  func() (int64, error) { return size("here", "att_1", "../../x", true) },
	} {
		if _, err := call(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for name, p := range map[string]FilePart{
		"gap":    {Offset: 4, Size: 5, Digest: good.Digest},
		"digest": {Size: 5, Digest: "../../x"},
		"offset": {Offset: -1, Size: 5, Digest: good.Digest},
		"size":   {Size: maxProofBytes + 1, Digest: good.Digest},
	} {
		if put(p, "of") == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if put(FilePart{Offset: 3, Size: 5, Digest: good.Digest}, "xx") == nil {
		t.Error("accepted a file with another checksum")
	}
	if n, _ := size("here", "att_1", good.Digest, true); n != 0 {
		t.Error("the wrong file is still there")
	}
	if put(good, "proof with more") == nil {
		t.Error("accepted more than the file has")
	}
	if err := put(good, "proof"); err != nil {
		t.Fatal(err)
	}
}

// The other laptop deletes its files only after all of them are saved here.
func TestResultIsHereBeforeTheOtherLaptopCleansUp(t *testing.T) {
	for _, tc := range []struct {
		name     string
		cuts     int64
		released int64
	}{{"a break is tried again", 1, 1}, {"the proof never came", 1000, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLinkedRun(t, initTempGitRepo(t), func(wt string, req ExecutionRequest) {
				putFile(t, filepath.Join(wt, "a.txt"), "a\n")
				putFile(t, filepath.Join(req.EvidenceDir, "run.log"), "it works")
			})
			l.links.cutProof.Store(tc.cuts)
			task := l.settle(l.create(nil))
			att := task.Attempts[0]
			if got := l.links.released.Load(); got != tc.released {
				t.Fatalf("released %d times, evidence errors %v", got, att.EvidenceErrors)
			}
			if saved := len(att.EvidenceErrors) == 0; saved != (tc.released == 1) {
				t.Fatalf("evidence errors %v", att.EvidenceErrors)
			}
			_, err := os.Stat(l.paths[0])
			if kept := err == nil; kept != (tc.released == 0) {
				t.Fatalf("worktree there: %v", err)
			}
		})
	}
}
