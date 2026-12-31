package agentcontrol

import (
	"math/rand"
	"strings"
	"testing"
	"time"
)

// withdrawals follow or precede a request and take it back. No list in the code
// names them: they are refused because the grammar does not know them.
var withdrawals = []string{
	"actually no, ask me first", "actually no", "ask me first", "but ask me first", "wait", "hold on",
	"nvm", "scratch that", "on second thought, light only", "let me decide", "except for push",
	"check with me before each step", "start by asking me", "do ask me first", "run everything past me",
	"continue only with my approval", "fix the login test with my approval", "change to light mode",
	"make sure I approve", "don't push", "not yet", "change it", "change this",
	"eh jangan, tanya aku dulu", "jngan", "gajadi", "ga jadi deh", "tapi tanya dulu", "tanya dulu ya",
	"kecuali push", "perbaiki test login tapi tanya dulu", "perbaiki test login sambil tanya aku",
	"tunggu aba-aba", "izin dulu ke aku", "ubah ke mode ringan", "ganti aja", "ubah ini",
}

var inPlaceWithdrawals = []string{
	"actually no, use a worktree", "use a worktree", "create a worktree", "make a separate copy first",
	"start in a new worktree", "add a worktree for this", "fix the login test in a worktree",
	"eh jangan, pakai worktree", "pakai worktree aja", "buat worktree baru", "bikin salinan dulu",
	"gajadi", "nvm", "wait", "ga jadi deh", "but ask me first", "tapi tanya dulu",
}

// withdrawnForms puts a withdrawal around a request in every usual layout.
func withdrawnForms(request, withdrawal string) []string {
	return []string{
		request + ". " + withdrawal + ".",
		request + "! " + withdrawal,
		request + ", " + withdrawal,
		request + " " + withdrawal,
		request + " - " + withdrawal,
		request + " \u2014 " + withdrawal,
		request + " (" + withdrawal + ")",
		request + " [" + withdrawal + "]",
		request + ": " + withdrawal,
		request + "\n" + withdrawal,
		request + "\n\n" + withdrawal,
		request + ".\r\n" + withdrawal,
		request + " \U0001F64F " + withdrawal,
		request + "\n\U0001F64F\n" + withdrawal,
		"- " + request + "\n- " + withdrawal,
		"1. " + request + "\n2. " + withdrawal,
		request + ". fix the login test. " + withdrawal,
		request + "\nfix the login test\n\n" + withdrawal,
		withdrawal + ". " + request,
		withdrawal + ", " + request,
		withdrawal + "\n" + request,
		withdrawal + "\n\n" + request,
		"- " + withdrawal + "\n- " + request,
		withdrawal + ":\n- " + request,
		"(" + withdrawal + ") " + request,
		withdrawal + " \U0001F64F " + request,
	}
}

func refuseAll(t *testing.T, judge func([]OwnerMessage, string) bool, quote string, messages []string) {
	t.Helper()
	at := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	for _, msg := range messages {
		if judge([]OwnerMessage{{Text: msg, At: at}}, quote) {
			t.Errorf("message %q still counts as a request", msg)
		}
	}
}

// A request that the same message takes back does not count, wherever and
// however the withdrawal is written (REQ-WBA-046).
func TestFullAutoWithdrawnInSameMessage(t *testing.T) {
	for _, request := range []string{"use full auto", "pakai full auto", "full auto aja"} {
		for _, w := range withdrawals {
			refuseAll(t, quoteAsksFullAuto, "full auto", withdrawnForms(request, w))
		}
	}
	refuseAll(t, quoteAsksFullAuto, "full auto", []string{
		"use full auto. use a worktree",
		"use full auto \u274c",
		"use full auto\n\U0001F44E",
		"use full auto. ok?",
		"use full auto. perbaiki test login, jngan push",
		"use full auto\n```\nask me first\n```",
		"use full auto\n> ask me first",
		"// full auto",
		"!full auto",
		"full auto buatkan aku rencana dulu",
	})
}

// The same rule keeps the separate worktree (REQ-WBA-021).
func TestInPlaceWithdrawnInSameMessage(t *testing.T) {
	for _, request := range []string{"work in the original folder", "langsung di folder asli", "no worktree"} {
		for _, w := range inPlaceWithdrawals {
			refuseAll(t, quoteAsksInPlace, request, withdrawnForms(request, w))
		}
	}
}

// Short requests with polite words, plain tasks and the other request keep
// working.
func TestPlainRequestsStillCount(t *testing.T) {
	var fullAuto, inPlace []sentenceCase
	for _, msg := range []string{
		"full auto", "full auto aja", "pakai full auto", "use full auto", "run it in full auto",
		"lanjut full auto aja", "lanjutkan full auto", "continue full auto", "kamu full auto aja",
		"perbaiki test login, pakai full auto", "perbaiki test login. pakai full auto",
		"perbaiki test login\npakai full auto", "pakai full auto\n\nperbaiki test login",
		"pakai full auto. tolong perbaiki halaman login dan tombol logout ya. makasih",
		"use full auto. fix the login test. thanks!", "fix the broken login test, use full auto",
		"use full auto to add a search form to the invoice page",
		"- fix the login test\n- add a logout button\n- full auto",
		"hi, use full auto. thank you \U0001F64F", "buat halaman login, full auto aja",
		"fix src/app.go and web/ui/main.tsx, full auto", "full auto buatkan halaman login",
		"use full auto. work in the original folder.", "ok\nfull auto", "work on the login page, use full auto",
	} {
		fullAuto = append(fullAuto, sentenceCase{msg, "full auto", true})
	}
	runSentenceCases(t, quoteAsksFullAuto, fullAuto)
	for _, msg := range []string{
		"work in the original folder. fix the login test.", "fix the login test\nwork in the original folder",
		"work in the original folder\nuse full auto", "please work in the original folder. thanks!",
	} {
		inPlace = append(inPlace, sentenceCase{msg, "work in the original folder", true})
	}
	runSentenceCases(t, quoteAsksInPlace, inPlace)
}

// A line that runs on into the subject names it and does not ask for it.
func TestRequestRunsOnFromLineAbove(t *testing.T) {
	refuseAll(t, quoteAsksFullAuto, "full auto", []string{
		"rename the button\nfull auto", "change the title to\nfull auto", "fix the bug\nin full auto",
		"write docs about\nfull auto", "fix the login test and full auto", "fix the login test and\nfull auto",
		"add a button, logout, full auto", "add buttons: login, full auto", "add buttons:\n- login\n- full auto",
		"add buttons\n\n- full auto\n- login", "fix:\n- full auto", "change the title: use full auto",
		"add buttons (login): full auto", "Please do this:\n- add buttons:\n  - full auto",
	})
	refuseAll(t, quoteAsksInPlace, "in the original folder", []string{
		"fix the crash\nin the original folder", "fix the bug, in the original folder",
	})
}

// A newer owner message that is not a plain task, a polite word or a clear
// request ends an older request, also when both carry the same time.
func TestNewerMessageTakesRequestBack(t *testing.T) {
	at := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	for _, gap := range []time.Duration{0, time.Minute} {
		for _, w := range withdrawals {
			msgs := []OwnerMessage{{Text: "use full auto", At: at}, {Text: w, At: at.Add(gap)}}
			if quoteAsksFullAuto(msgs, "use full auto") {
				t.Errorf("full auto still counts after a newer %q", w)
			}
		}
		for _, w := range append([]string{"should you work there?"}, inPlaceWithdrawals...) {
			msgs := []OwnerMessage{{Text: "work in the original folder", At: at}, {Text: w, At: at.Add(gap)}}
			if quoteAsksInPlace(msgs, "work in the original folder") {
				t.Errorf("the original folder still counts after a newer %q", w)
			}
		}
	}
	for _, harmless := range []string{"thanks", "fix the login test", "use full auto"} {
		msgs := []OwnerMessage{{Text: "work in the original folder", At: at}, {Text: harmless, At: at.Add(time.Minute)}}
		if !quoteAsksInPlace(msgs, "work in the original folder") {
			t.Errorf("a newer harmless %q ended the request", harmless)
		}
	}
	msgs := []OwnerMessage{{Text: "actually no, ask me first", At: at}, {Text: "use full auto", At: at.Add(time.Minute)}}
	if !quoteAsksFullAuto(msgs, "use full auto") {
		t.Error("a newer clear request must count after an older withdrawal")
	}
}

// dictionaryWords are ordinary words outside the grammar.
var dictionaryWords = strings.Fields(`harbor velvet copper lantern meadow whisper orbit pepper gravel saddle
	thunder marble pigeon ribbon walnut anchor blanket candle desert engine feather garden hammer island
	jungle kettle ladder magnet needle ocean pillow quartz river shadow timber umbrella valley window
	approve confirm hesitate pause consult notify supervise together yourself carefully gradually however
	unfortunately whenever perhaps nothing everybody myself yours mine approval permission interactively
	awan batu cermin daun embun gunung hujan jendela kapal langit matahari nelayan ombak pohon rumput
	sungai tanah udara wayang yakin tanya izin setuju sabar pelan bertahap bareng bersama sendiri
	jangan bukan tunggu ragu mungkin kecuali seandainya biarkan pastikan sebelumnya`)

// A request plus any sentence with words that the grammar does not know is
// refused, so no withdrawal needs to be on a list.
func TestRequestWithUnknownWordsIsRefused(t *testing.T) {
	rng := rand.New(rand.NewSource(101))
	word := func() string {
		if rng.Intn(2) == 0 {
			return dictionaryWords[rng.Intn(len(dictionaryWords))]
		}
		// The zq start keeps a made-up word out of every list.
		b := []byte("zq")
		for range 1 + rng.Intn(7) {
			b = append(b, byte('a'+rng.Intn(26)))
		}
		return string(b)
	}
	known := strings.Fields("fix the login test in page for it please ok use run perbaiki halaman pakai ya")
	requests := []struct {
		text  string
		quote string
		judge func([]OwnerMessage, string) bool
	}{
		{"use full auto", "use full auto", quoteAsksFullAuto},
		{"perbaiki test login, pakai full auto", "pakai full auto", quoteAsksFullAuto},
		{"work in the original folder", "work in the original folder", quoteAsksInPlace},
		{"tanpa worktree", "tanpa worktree", quoteAsksInPlace},
	}
	for i := range 4000 {
		var words []string
		for range 1 + rng.Intn(6) {
			words = append(words, word())
		}
		if i%2 == 1 { // one unknown word inside words that the grammar knows
			words = []string{"fix", "the", "login", "test"}
			for range rng.Intn(4) {
				words = append(words, known[rng.Intn(len(known))])
			}
			at := rng.Intn(len(words) + 1)
			words = append(words[:at], append([]string{word()}, words[at:]...)...)
		}
		r := requests[rng.Intn(len(requests))]
		forms := withdrawnForms(r.text, strings.Join(words, " "))
		msg := forms[rng.Intn(len(forms))]
		if r.judge([]OwnerMessage{{Text: msg, At: time.Unix(1, 0)}}, r.quote) {
			t.Errorf("round %d: message %q counts as a request", i, msg)
		}
	}
}
