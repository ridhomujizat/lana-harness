package agentcontrol

import (
	"testing"
	"time"
)

type sentenceCase struct {
	message string
	quote   string
	want    bool
}

func runSentenceCases(t *testing.T, judge func([]OwnerMessage, string) bool, cases []sentenceCase) {
	t.Helper()
	at := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	for _, tc := range cases {
		t.Run(tc.message, func(t *testing.T) {
			if got := judge([]OwnerMessage{{Text: tc.message, At: at}}, tc.quote); got != tc.want {
				t.Fatalf("message %q quote %q = %v, want %v", tc.message, tc.quote, got, tc.want)
			}
		})
	}
}

// Sentences that avoid, remove, replace or only talk about full auto must not
// turn it on, also when the avoiding word is on no list (REQ-WBA-046).
func TestFullAutoAvoidingAndTopicalSentences(t *testing.T) {
	var cases []sentenceCase
	for _, msg := range []string{
		// Avoid, remove, replace.
		"avoid full auto", "avoid using full auto", "please avoid running in full auto",
		"hindari full auto", "hindari pakai full auto", "tolong hindari kerja di full auto",
		"remove full auto", "remove this, full auto", "get rid of this: full auto", "hapus full auto",
		"disable full auto", "nonaktifkan full auto", "cancel full auto", "batalkan full auto",
		"batalkan pakai full auto", "quit using full auto", "hentikan pakai full auto",
		"eschew using full auto", "shun, full auto", "steer clear of using full auto",
		"use ask instead of full auto", "use light mode rather than full auto",
		"pakai mode ringan daripada full auto", "do anything but full auto",
		"do everything except full auto", "run it after removing full auto",
		"make this less full auto", "set it back from full auto",
		"fix the login test but avoid using full auto", "fix the login test and avoid using full auto",
		"fix the login test and eschew using full auto", "fix the login test, avoid using full auto",
		"perbaiki test login dan hindari pakai full auto",
		"full auto: disable", "full auto, forget it", "full auto: avoid", "full auto, ask me first",
		"use full auto, just kidding", "use full auto for nothing", "set full auto to false",
		"change using full auto", "do refrain using full auto", "make this one block using full auto",
		"avoid work in the original folder in full auto", "use full auto to avoid the original folder",
		"full auto = false", "~~full auto~~", "> full auto",
		// Talks about full auto as a feature.
		"fix the bug in full auto", "fix full auto", "test full auto", "build full auto",
		"make full auto for all agents", "buat full auto untuk semua agent",
		"fix the agent that runs in full auto", "fix the refusal to run in full auto",
		"fix the test failing in full auto", "perbaiki tes yang gagal di full auto",
		"work on full auto", "make the full auto button blue", "use full auto for the button label",
		"change the title: full auto", "rename the button, full auto", "write docs about using full auto",
		"add a settings page with full auto", "enable full auto in the settings docs",
		"full auto for dummies", "full auto to the trash", "the full auto mode", "semi full auto",
		// The avoiding word is in another line, list header or later sentence.
		"avoid\nfull auto", "please do not use\nfull auto", "do not use:\nfull auto",
		"steer clear of\nfull auto", "if the tests pass\nuse full auto", "use full auto\nunless it pushes",
		"Things to avoid:\n- commits\n- full auto", "Out of scope:\n\n1. full auto",
		"use full auto. Actually no.", "use full auto. just kidding", "pakai full auto. eh batal",
		"use full auto. Actually, do not use full auto.", "avoid running app.go in full auto",
		// Anything else in the message refuses the request, also when it does
		// not speak about full auto.
		"the login page shows 500\nuse full auto", "full auto\n\ndon't touch main",
		"use full auto. jangan push ke main",
	} {
		cases = append(cases, sentenceCase{msg, "full auto", false})
	}
	for _, msg := range []string{
		"use full auto mode", "use the full auto mode", "switch to full auto", "go full auto",
		"set it to full auto", "set this one to full auto", "ok, full auto", "yes, use full auto",
		"suruh agent full auto", "suruh agentnya kerja full auto", "kerjakan ini dengan full auto",
		"do it with full auto", "aktifkan full auto ya", "full-auto aja", "Full Auto!",
		"use full auto for the login task", "enable full auto for this one",
		"fix the login test and use full auto", "perbaiki test login pakai full auto",
		"full auto: fix the login test and the logout test", "full auto, kerjakan ini",
		"fix src/app.go in full auto", "full auto. fix the login test",
		"fix the login test\nfull auto", "Please do this:\n- fix the login test\n- full auto", "full auto 🙏",
		"work in the original folder in full auto", "use full auto, no worktree", "no worktree\nuse full auto",
		"kerjakan di folder asli pakai full auto", "use full auto without a worktree",
	} {
		cases = append(cases, sentenceCase{msg, "full auto", true})
	}
	runSentenceCases(t, quoteAsksFullAuto, cases)
}

// Sentences that avoid the original folder or only talk about it or about the
// worktree option keep the separate worktree (REQ-WBA-021).
func TestInPlaceAvoidingAndTopicalSentences(t *testing.T) {
	runSentenceCases(t, quoteAsksInPlace, []sentenceCase{
		{"avoid working in the original folder", "in the original folder", false},
		{"please avoid work in the original folder", "work in the original folder", false},
		{"hindari kerja di folder asli", "kerja di folder asli", false},
		{"remove the no worktree option", "no worktree", false},
		{"add a no worktree option", "no worktree", false},
		{"the no worktree option", "no worktree", false},
		{"hapus opsi tanpa worktree", "tanpa worktree", false},
		{"fix the no worktree mode", "no worktree", false},
		{"fix no worktree", "no worktree", false},
		{"no worktree option: remove it", "no worktree", false},
		{"fix the bug in the original folder", "in the original folder", false},
		{"fix the agent that runs in the original folder", "in the original folder", false},
		{"fix the crash when started without a worktree", "without a worktree", false},
		{"leave the work in the original folder", "in the original folder", false},
		{"eschew working in the original folder", "in the original folder", false},
		{"work anywhere but in the original folder", "in the original folder", false},
		{"use a copy instead of work in the original folder", "work in the original folder", false},
		{"fix the login test and avoid work in the original folder", "in the original folder", false},
		{"work in the original folder is forbidden", "work in the original folder", false},
		{"work in the original folder of the backup", "work in the original folder", false},
		{"dilarang langsung di folder asli", "langsung di folder asli", false},
		{"avoid\nwork in the original folder", "work in the original folder", false},
		{"Forbidden:\n- work in the original folder", "work in the original folder", false},
		{"work in the original folder. Actually no.", "work in the original folder", false},
		{"no worktree. Avoid the original folder.", "no worktree", false},

		{"work in the original folder without a worktree", "in the original folder", true},
		{"work in the original folder, no worktree", "no worktree", true},
		{"use the original folder", "use the original folder", true},
		{"pakai folder asli aja", "pakai folder asli", true},
		{"kerjakan ini langsung di folder asli", "langsung di folder asli", true},
		{"run the agent in the original repo", "in the original repo", true},
		{"use no worktree and fix the login test", "use no worktree", true},
		{"no worktree, please", "no worktree", true},
		{"in the original folder", "in the original folder", true},
		{"work in the original folder in full auto", "in the original folder", true},
		{"full auto, tanpa worktree", "tanpa worktree", true},
		{"hindari full auto di folder asli", "di folder asli", false},
		{"no full auto in the original folder", "in the original folder", false},
	})
}

// A newer message that only warns about the original folder also ends an older
// yes.
func TestInPlaceNewerAvoidEndsOlderYes(t *testing.T) {
	at := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	msgs := []OwnerMessage{
		{Text: "work in the original folder", At: at},
		{Text: "avoid the original folder", At: at.Add(time.Minute)},
	}
	if quoteAsksInPlace(msgs, "work in the original folder") {
		t.Fatal("an older yes counted after a newer 'avoid the original folder'")
	}
}

// A write-in answer is typed as key presses, so a newline or Tab in it would
// submit or move the dialog.
func TestWriteInAnswerHasNoNewlineOrTab(t *testing.T) {
	for in, want := range map[string]string{
		"use port\n8080":              "use port 8080",
		"use port\t8080":              "use port 8080",
		"a\r\n\r\n\tb":                "a b",
		"\n\tkeep  two spaces\n":      "keep  two spaces",
		"\x1b[Bfirst\nsecond\x03\x7f": "first second",
		"plain":                       "plain",
		"\n\t\r":                      "",
	} {
		if got := sanitizeAnswerText(in); got != want {
			t.Errorf("sanitizeAnswerText(%q) = %q, want %q", in, got, want)
		}
	}
}
