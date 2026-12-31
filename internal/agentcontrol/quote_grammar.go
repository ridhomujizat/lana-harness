package agentcontrol

import (
	"regexp"
	"strings"
	"unicode"
)

// The quote grammar decides whether an owner message asks for something, for
// example Full auto or work in the original folder. It judges the whole
// message and knows only what is harmless: a request, a plain task or a polite
// word, all from the closed word lists below. Any other word, mark or order
// refuses the message, so a withdrawal, a condition or a typo needs no list.

// subject is what an owner message can ask for.
type subject int

const (
	subjectFullAuto subject = iota
	subjectInPlace
	subjectCount
)

// span is one place where a subject stands in the words of a clause.
type span struct {
	start, end int
	kind       spanKind
}

type spanKind int

const (
	spanFullAuto   spanKind = iota // full auto
	spanLocation                   // in the original folder, di folder asli
	spanFolder                     // the original folder, folder asli
	spanNoWorktree                 // no worktree
	spanWithout                    // without a worktree, tanpa worktree
)

func wordSet(list string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(list) {
		out[w] = true
	}
	return out
}

func wordPhrases(phrases ...string) [][]string {
	out := make([][]string, len(phrases))
	for i, p := range phrases {
		out[i] = strings.Fields(p)
	}
	return out
}

var (
	// politeWords may stand alone or around a request or task.
	politeWords = wordSet(`please pls plz tolong mohon kindly thanks thank makasih thx ok oke okay yes yep yup
		ya yaa yah sip siap sure dong deh sih aja saja now sekarang segera just langsung directly mode coba
		hi hello halo hai`)
	politePhrases = wordPhrases("thank you", "terima kasih")

	// requestVerbs may stand before the subject, with an optional object.
	requestVerbs = wordSet(`use pakai pake gunakan suruh jalankan jalanin run make set enable aktifkan
		nyalakan nyalain mulai start bikin buat do work go kerja kerjakan kerjain lakukan switch turn stay
		continue lanjut lanjutkan lanjutin`)
	// objectOnlyVerbs need an object: "make it full auto" asks, "make full
	// auto" can mean to build it.
	objectOnlyVerbs = wordSet(`make bikin buat`)
	folderVerbs     = wordSet(`use pakai pake gunakan`)
	pronounObjects  = wordPhrases("this one", "this task", "this work", "this job", "this", "it", "all of it",
		"everything", "tugas ini", "kerjaan ini", "task ini", "yang ini", "ini", "semuanya", "semua")
	requestObjects = append(wordPhrases("on it", "on this", "the coding agent", "the agent", "coding agent",
		"agent ini", "agentnya", "agent", "claude code", "claude", "codex", "dia"), pronounObjects...)
	fullAutoLinks = wordSet(`in to using with on di dalam pada pakai pake dengan secara ke jadi`)
	// bareFullAutoLinks link without a verb or object before them.
	bareFullAutoLinks = wordSet(`in using di pakai pake`)
	// taskFullAutoLinks join a task to "full auto". "with" is missing: "a page
	// with full auto" describes the page.
	taskFullAutoLinks = wordSet(`in using di dalam pakai pake secara`)
	placeLinks        = wordSet(`in di dalam`)
	scopeLinks        = wordSet(`for untuk buat bagi`)
	clauseLinks       = wordSet(`and dan then lalu terus trus`)

	taskVerbs = wordSet(`fix add build create implement refactor update write test run do make finish complete
		continue migrate improve change rename move clean optimize port upgrade handle solve resolve debug
		polish review start perbaiki benerin betulkan beresin bereskan kerjakan kerjain buat buatkan bikin
		bikinin tambah tambahkan tambahin ubah ganti lanjut lanjutkan lanjutin selesaikan selesain jalankan
		jalanin rapikan rapihin garap implementasikan pindahkan tulis lakukan`)
	// doingVerbs are a full task without an object.
	doingVerbs = wordSet(`do run start continue finish complete kerjakan kerjain lakukan lanjut lanjutkan
		lanjutin selesaikan selesain`)
	// pronounVerbs take "it" or "ini". "change it" is missing: it can mean the
	// request itself.
	pronounVerbs = wordSet(`do run start continue finish complete kerjakan kerjain lakukan lanjut lanjutkan
		lanjutin selesaikan selesain fix build test refactor implement review solve resolve debug perbaiki
		benerin betulkan beresin bereskan garap`)

	determiners = wordSet(`the a an this its their all semua`)
	// adjectives stand only before a noun, so "the test failing" is no task.
	adjectives = wordSet(`new broken failing flaky slow missing wrong unused small big main red blue green
		light dark empty responsive`)
	objectLinks = wordSet(`in on for of to with from di untuk pada dengan dari ke`)
	// taskNouns are the things a plain task can be about. Words that can speak
	// about a request stay out: approval, permission, question, mode, setting,
	// option, plan, step, folder, repo, worktree, copy, agent.
	taskNouns = wordSet(`app api endpoint route server client backend frontend database db schema migration
		query cache login logout signin signup register registration auth authentication token user account
		profile password email search filter sort pagination list table row column card form field checkbox
		dropdown menu sidebar navbar header footer banner modal dialog popup image logo screen view dashboard
		home landing layout style css html theme color font chart graph report export import upload download
		payment invoice order cart checkout product price shop store blog post article test unit integration
		e2e suite coverage lint linter typecheck type build function method class component module package
		library script command cli website web site performance speed memory security validation typo
		translation animation task work job
		halaman tampilan layar gambar ikon warna tema daftar tabel kartu formulir kolom baris pencarian
		pengguna akun pembayaran tagihan pesanan produk keranjang toko harga laporan dokumentasi dokumen tes
		pengujian fungsi komponen modul data catatan tugas kerjaan pekerjaan baru kecil besar utama merah biru
		hijau gelap terang ini ` + fileNoun)
	// defectNouns can sit in the subject: "fix the bug in full auto".
	defectNouns = wordSet(`bug error issue problem failure crash warning result log output code logic file
		masalah kesalahan galat kode berkas hasil`)
	// textNouns can carry the subject as text: "rename the button, full auto".
	textNouns = wordSet(`title label text name button heading wording headline icon tooltip page doc docs
		readme guide changelog message notification term feature fitur tombol judul teks nama pesan`)

	// fileNameRE finds a file name, which counts as one noun of a task.
	fileNameRE = regexp.MustCompile(`(?i)[\w-]+(?:[./][\w-]+)*\.(?:go|tsx?|jsx?|mjs|py|rb|rs|java|kt|swift|php|` +
		`c|h|cpp|cs|vue|css|scss|html|json|ya?ml|toml|sql|sh|md|txt)\b`)
	listItemRE = regexp.MustCompile(`^\s*(?:[-*•+]|\d{1,3}[.)])\s+`)
)

const (
	fileNoun = "sourcefile"
	// clauseMarks end a clause.
	clauseMarks = ",:()[]\u2013\u2014"
	// harmlessMarks are the only marks an owner message may hold. Any other one
	// (?, quotes, `, =, ~, >, /, a cross or thumbs down) makes it unclear.
	harmlessMarks = clauseMarks + ".;!-*\u2026" +
		"🙏👍✅🚀🔥🙂😊😀😁🎉\ufe0f\U0001F3FB\U0001F3FC\U0001F3FD\U0001F3FE\U0001F3FF"
)

// ownerSentence is one sentence of an owner message.
type ownerSentence struct {
	text string
	// runsOn is set when the line above is unfinished, so both may be one
	// sentence.
	runsOn bool
	// listed is set for text that a line above introduces.
	listed bool
	asks   [subjectCount]bool
}

// ownerSentences splits an owner message into sentences.
func ownerSentences(message string) []ownerSentence {
	text := strings.ReplaceAll(message, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	var out []ownerSentence
	unfinished, colon, listHead := false, false, false
	for _, line := range strings.Split(text, "\n") {
		mark := listItemRE.FindString(line)
		line = strings.TrimSpace(line[len(mark):])
		if line == "" {
			unfinished = false
			continue
		}
		item := mark != ""
		listed := colon || (item && listHead)
		for i, sentence := range splitLineSentences(line) {
			out = append(out, ownerSentence{text: sentence, runsOn: i == 0 && unfinished && !item, listed: listed})
		}
		unfinished = !strings.ContainsAny(line[len(line)-1:], ".!?;")
		colon = strings.HasSuffix(line, ":") || (item && colon)
		listHead = (unfinished && !item) || (item && listHead)
	}
	return out
}

// splitLineSentences splits a line at sentence ends. A mark inside a word, as
// in app.go, does not end a sentence.
func splitLineSentences(line string) []string {
	runes := []rune(line)
	var out []string
	start := 0
	for i, r := range runes {
		if !strings.ContainsRune(".!?;", r) || (i+1 < len(runes) && isWordRune(runes[i+1])) {
			continue
		}
		out = append(out, strings.TrimSpace(string(runes[start:i+1])))
		start = i + 1
	}
	if s := strings.TrimSpace(string(runes[start:])); s != "" {
		out = append(out, s)
	}
	return out
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// clearMarks reports whether a sentence holds only letters, digits, spaces and
// harmless marks, with no sentence end inside a word.
func clearMarks(sentence string) bool {
	runes := []rune(sentence)
	for i, r := range runes {
		if isWordRune(r) || unicode.IsSpace(r) {
			continue
		}
		if !strings.ContainsRune(harmlessMarks, r) {
			return false
		}
		if strings.ContainsRune(".;!", r) && i+1 < len(runes) && isWordRune(runes[i+1]) {
			return false
		}
	}
	return true
}

// judgeMessage splits an owner message into sentences and marks what each one
// asks for. It returns false when any part of the message is not a request, a
// plain task or a polite word.
func judgeMessage(message string) ([]ownerSentence, bool) {
	sentences := ownerSentences(message)
	var j messageJudge
	for i := range sentences {
		if !j.sentence(&sentences[i]) {
			return nil, false
		}
	}
	return sentences, true
}

type clauseKind int

const (
	clauseNone    clauseKind = iota
	clauseTask               // fix the login test
	clauseItem               // the logout test, in an open list after a task
	clauseRequest            // use full auto
)

// messageJudge holds what stands before the clause that is judged.
type messageJudge struct {
	previous []string
	kind     clauseKind
	joined   bool // a word such as "and" stands before the clause
	named    bool // a colon after a task introduces the clause: "add buttons: ..."
	listName bool // the same for the lines under a header
}

func (j *messageJudge) sentence(s *ownerSentence) bool {
	if !s.runsOn {
		*j = messageJudge{listName: j.listName, named: s.listed && j.listName}
	}
	text := fileNameRE.ReplaceAllString(s.text, fileNoun)
	if !clearMarks(text) {
		return false
	}
	text = strings.ReplaceAll(text, " - ", ", ")
	for text != "" {
		part, marks := text, ""
		if i := strings.IndexAny(text, clauseMarks); i >= 0 {
			part, marks = text[:i], text[i:]
		}
		text = strings.TrimLeft(marks, clauseMarks+" ")
		if !j.part(part, &s.asks) {
			return false
		}
		if strings.Contains(strings.TrimSuffix(marks, text), ":") {
			j.named = j.named || !j.introduces()
		}
	}
	if !s.listed {
		j.listName = !j.introduces()
	} else if strings.HasSuffix(s.text, ":") {
		j.listName = j.listName || !j.introduces()
	}
	return true
}

// introduces reports whether the clause before a colon or list can introduce a
// request: another request, polite words or "do this". After any other task,
// such as "add buttons", the text can be the thing the task is about.
func (j *messageJudge) introduces() bool {
	switch j.kind {
	case clauseNone, clauseRequest:
		return true
	case clauseTask:
		return doingVerbs[j.previous[0]] && isPronoun(j.previous[1:])
	}
	return false
}

// part judges the text between two clause marks, split at joining words.
func (j *messageJudge) part(text string, asks *[subjectCount]bool) bool {
	words := quoteWords(text)
	start := 0
	for i := 0; i <= len(words); i++ {
		if i < len(words) && !clauseLinks[words[i]] {
			continue
		}
		if len(trimPolite(words[start:i])) > 0 {
			if !j.clause(words[start:i], asks) {
				return false
			}
			j.joined = false
		}
		if i < len(words) {
			j.joined = true
		}
		start = i + 1
	}
	return true
}

func (j *messageJudge) clause(clause []string, asks *[subjectCount]bool) bool {
	auto, hasAuto := findFullAuto(clause)
	place, hasPlace := findInPlace(clause)
	kind := clauseRequest
	switch {
	case hasAuto && hasPlace:
		// Without either subject, the rest must still ask for the other.
		withoutPlace, withoutAuto := withoutSpan(clause, place), withoutSpan(clause, auto)
		one, ok := findFullAuto(withoutPlace)
		two, ok2 := findInPlace(withoutAuto)
		if !ok || !ok2 || !j.asks(withoutPlace, one) || !j.asks(withoutAuto, two) {
			return false
		}
		asks[subjectFullAuto], asks[subjectInPlace] = true, true
	case hasAuto:
		if !j.asks(clause, auto) {
			return false
		}
		asks[subjectFullAuto] = true
	case hasPlace:
		if !j.asks(clause, place) {
			return false
		}
		asks[subjectInPlace] = true
	case isTask(clause):
		kind = clauseTask
	case (j.kind == clauseTask || j.kind == clauseItem) && isObject(trimPolite(clause)):
		kind = clauseItem
		if j.joined {
			kind = clauseTask // "and" closes the list
		}
	default:
		return false
	}
	j.previous, j.kind = trimPolite(clause), kind
	return true
}

// asks judges the words before and after the subject of one clause.
func (j *messageJudge) asks(clause []string, at span) bool {
	before, after := dropPolite(clause[:at.start]), clause[at.end:]
	if at.kind == spanFullAuto && len(before) == 1 && before[0] == "kamu" &&
		len(after) > 0 && (after[0] == "aja" || after[0] == "saja") {
		before = nil // "kamu full auto aja" asks, "kamu full auto" can state it
	}
	if j.named || (!requestLead(before, at.kind) && !taskLeadsTo(before, at.kind)) {
		return false
	}
	linked := len(before) == 1 && placeLinks[before[0]]
	if (len(before) == 0 || linked) && !j.standsAlone(linked || at.kind == spanLocation) {
		return false
	}
	return tailFits(after)
}

// standsAlone reports whether a subject without a verb is a request of its own
// and does not go on with the task before it, as in "fix login and full auto",
// "change the title, full auto" or "fix the bug, in full auto".
func (j *messageJudge) standsAlone(located bool) bool {
	if j.kind == clauseItem || (j.kind == clauseTask && j.joined) {
		return false
	}
	if j.kind != clauseTask {
		return true
	}
	last := j.previous[len(j.previous)-1]
	return !isNoun(last, textNouns) && (!located || !isNoun(last, defectNouns))
}

// withoutSpan returns the words without one subject and, for full auto, without
// the word that links it ("in full auto").
func withoutSpan(words []string, at span) []string {
	start := at.start
	if at.kind == spanFullAuto && start > 0 && taskFullAutoLinks[words[start-1]] {
		start--
	}
	return append(append([]string(nil), words[:start]...), words[at.end:]...)
}

// requestLead reads "[verb] [object] [verb] [link] [the]" before the subject.
func requestLead(rest []string, kind spanKind) bool {
	verb := ""
	if len(rest) > 0 && requestVerbs[rest[0]] {
		verb, rest = rest[0], rest[1:]
		if verb == "turn" || verb == "switch" {
			if len(rest) == 0 || (rest[0] != "on" && (verb == "turn" || rest[0] != "to")) {
				return false
			}
			rest = rest[1:]
		}
	}
	rest, object := dropPhrase(dropPolite(rest), requestObjects)
	if objectOnlyVerbs[verb] && !object {
		return false
	}
	if object && len(rest) > 0 && requestVerbs[rest[0]] && !fullAutoLinks[rest[0]] {
		rest = rest[1:]
	}
	rest = dropPolite(rest)
	switch kind {
	case spanFullAuto:
		if len(rest) > 0 && fullAutoLinks[rest[0]] {
			// "work on full auto" is about the feature.
			if !object && (rest[0] == "on" || (verb == "" && !bareFullAutoLinks[rest[0]])) {
				return false
			}
			rest = rest[1:]
		}
		if verb != "" && len(rest) > 0 && rest[0] == "the" {
			rest = rest[1:]
		}
	case spanFolder:
		if !folderVerbs[verb] {
			return false
		}
	}
	return len(rest) == 0
}

// taskLeadsTo reports whether words are a task done with the subject, such as
// "fix the login test in" before "full auto".
func taskLeadsTo(words []string, kind spanKind) bool {
	place := true
	switch kind {
	case spanFullAuto:
		if len(words) == 0 || !taskFullAutoLinks[words[len(words)-1]] {
			return false
		}
		place = placeLinks[words[len(words)-1]]
		words = words[:len(words)-1]
	case spanLocation, spanWithout:
	default:
		return false
	}
	words = trimPolite(words)
	if !isTask(words) {
		return false
	}
	last := words[len(words)-1]
	return !place || (!isNoun(last, defectNouns) && !isNoun(last, textNouns))
}

// isTask reports whether words are a plain task: a known verb with an object
// made of known words, for example "fix the login test".
func isTask(words []string) bool {
	words = trimPolite(words)
	if len(words) == 0 {
		return false
	}
	verb, object := words[0], words[1:]
	if verb == "work" && len(object) > 0 && object[0] == "on" {
		return isPronoun(object[1:]) || isObject(object[1:])
	}
	switch {
	case !taskVerbs[verb]:
		return false
	case len(object) == 0:
		return doingVerbs[verb]
	case isPronoun(object):
		return pronounVerbs[verb]
	}
	return isObject(object) || (doingVerbs[verb] && isTask(object))
}

func isPronoun(words []string) bool {
	rest, ok := dropPhrase(words, pronounObjects)
	return ok && len(rest) == 0
}

// isObject reports whether words are known nouns, joined by known links: "the
// login test", "a search form on the invoice page".
func isObject(words []string) bool {
	for {
		if len(words) > 0 && determiners[words[0]] {
			words = words[1:]
		}
		for len(words) > 0 && adjectives[words[0]] {
			words = words[1:]
		}
		n := 0
		for n < len(words) && isTaskNoun(words[n]) {
			n++
		}
		if n == 0 {
			return false
		}
		if n == len(words) {
			return true
		}
		if !objectLinks[words[n]] {
			return false
		}
		words = words[n+1:]
	}
}

func isTaskNoun(word string) bool {
	return isNoun(word, taskNouns) || isNoun(word, defectNouns) || isNoun(word, textNouns) ||
		strings.Trim(word, "0123456789") == ""
}

// isNoun looks a noun up, also as a plural or with the Indonesian -nya.
func isNoun(word string, nouns map[string]bool) bool {
	return nouns[word] || nouns[strings.TrimSuffix(word, "s")] || nouns[strings.TrimSuffix(word, "nya")]
}

// tailFits judges the words after the subject: polite words, "for this", what
// the request is for, a task, or in place words again.
func tailFits(words []string) bool {
	words = dropPolite(words)
	if len(words) == 0 {
		return true
	}
	if at, found := findInPlace(words); found {
		return at.start == 0 && tailFits(words[at.end:])
	}
	if words[0] == "buatkan" {
		return isTask(words)
	}
	if words[0] != "to" && !scopeLinks[words[0]] {
		return false
	}
	scope := words[1:]
	if rest, ok := dropPhrase(scope, pronounObjects); ok && words[0] != "to" {
		return len(dropPolite(rest)) == 0
	}
	if isTask(scope) {
		return true
	}
	for _, w := range scope {
		if isNoun(w, textNouns) {
			return false // "use full auto for the button label"
		}
	}
	return words[0] != "to" && isObject(trimPolite(scope))
}

func hasTokenPrefix(words []string, prefix []string) bool {
	if len(words) < len(prefix) {
		return false
	}
	for i := range prefix {
		if words[i] != prefix[i] {
			return false
		}
	}
	return true
}

// dropPhrase removes the first listed phrase that words start with. Longer
// phrases must stand before their own beginning in the list.
func dropPhrase(words []string, phrases [][]string) ([]string, bool) {
	for _, p := range phrases {
		if hasTokenPrefix(words, p) {
			return words[len(p):], true
		}
	}
	return words, false
}

// dropPolite removes polite words at the start.
func dropPolite(words []string) []string {
	for len(words) > 0 {
		if rest, ok := dropPhrase(words, politePhrases); ok {
			words = rest
			continue
		}
		if !politeWords[words[0]] {
			break
		}
		words = words[1:]
	}
	return words
}

// trimPolite removes polite words at both ends.
func trimPolite(words []string) []string {
	words = dropPolite(words)
	for len(words) > 0 && politeWords[words[len(words)-1]] {
		words = words[:len(words)-1]
	}
	return words
}

func findFullAuto(words []string) (span, bool) {
	for i := 0; i+1 < len(words); i++ {
		if words[i] == "full" && words[i+1] == "auto" {
			return span{start: i, end: i + 2, kind: spanFullAuto}, true
		}
	}
	return span{}, false
}

var (
	noWorktreePhrases = wordPhrases("no separate worktree", "no new worktree", "no extra worktree",
		"no worktree")
	withoutWorktreePhrases = wordPhrases("without a separate worktree", "without a new worktree",
		"without separate worktree", "without a worktree", "without worktree", "tanpa worktree terpisah",
		"tanpa worktree baru", "tanpa worktree")
	englishFolderNouns    = wordSet(`folder repo repository directory checkout`)
	indonesianFolderNouns = wordSet(`folder repo repositori direktori`)
)

// findInPlace finds words for the original folder or for no separate worktree.
func findInPlace(words []string) (span, bool) {
	for i := range words {
		rest := words[i:]
		if after, ok := dropPhrase(rest, noWorktreePhrases); ok {
			return span{i, len(words) - len(after), spanNoWorktree}, true
		}
		if after, ok := dropPhrase(rest, withoutWorktreePhrases); ok {
			return span{i, len(words) - len(after), spanWithout}, true
		}
		if placeLinks[rest[0]] {
			if n := originalFolder(rest[1:]); n > 0 {
				return span{i, i + 1 + n, spanLocation}, true
			}
		}
		if n := originalFolder(rest); n > 0 {
			return span{i, i + n, spanFolder}, true
		}
	}
	return span{}, false
}

// originalFolder returns how many words at the start name the original folder.
func originalFolder(words []string) int {
	n := 0
	if len(words) > 0 && words[0] == "the" {
		n = 1
	}
	if len(words) >= n+2 && words[n] == "original" && englishFolderNouns[words[n+1]] {
		return n + 2
	}
	if len(words) >= 2 && indonesianFolderNouns[words[0]] && words[1] == "asli" {
		return 2
	}
	return 0
}
