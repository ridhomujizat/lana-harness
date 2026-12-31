package agentcontrol

import (
	"slices"
	"time"
	"unicode/utf8"
)

// fullAutoQuoteRefusal tells the agent what to do when the owner's words do not
// clearly ask for Full auto (REQ-WBA-046).
const fullAutoQuoteRefusal = "the quoted words are not an owner request for full auto; ask the owner to say it plainly, or go on without Full auto"

// inPlaceQuoteRefusal is the same for work in the original folder (REQ-WBA-021).
const inPlaceQuoteRefusal = "the quoted words are not an owner request to work in the original folder that still counts; ask the owner to say it plainly in a new message"

// quoteAsksFullAuto is quoteAsksFullAutoFor without a request time.
func quoteAsksFullAuto(msgs []OwnerMessage, quote string) bool {
	return quoteAsksFullAutoFor(msgs, quote, time.Time{})
}

// quoteAsksFullAutoFor reports whether quote is part of a clear owner request
// for full auto that no newer message takes back. The message must not be older
// than the owner's request for this work.
func quoteAsksFullAutoFor(msgs []OwnerMessage, quote string, requestAt time.Time) bool {
	return containsWordPhrase(quoteWords(quote), "full", "auto") &&
		requestCounts(msgs, quote, subjectFullAuto, requestAt)
}

// quoteAsksInPlace reports whether quote is part of a clear owner request to
// work in the original folder without a separate copy that no newer message
// takes back.
func quoteAsksInPlace(msgs []OwnerMessage, quote string) bool {
	return requestCounts(msgs, quote, subjectInPlace, time.Time{})
}

// requestCounts looks for the newest owner message that asks for want and
// checks that quote stands in the asking sentence. It gives up at the first
// message, from the newest on, that the closed grammar does not accept as a
// whole: such a message can take an older request back.
func requestCounts(msgs []OwnerMessage, quote string, want subject, notBefore time.Time) bool {
	newestFirst := slices.Clone(msgs)
	slices.Reverse(newestFirst)
	slices.SortStableFunc(newestFirst, func(a, b OwnerMessage) int { return b.At.Compare(a.At) })
	for _, m := range newestFirst {
		if m.At.Before(notBefore) {
			return false
		}
		sentences, ok := judgeMessage(m.Text)
		if !ok {
			return false
		}
		if slices.ContainsFunc(sentences, func(s ownerSentence) bool { return s.asks[want] }) {
			quoted, ok := quotedSentence(sentences, quote)
			return ok && sentences[quoted].asks[want]
		}
	}
	return false
}

// newestOwnerMessageAt returns the time of the newest owner message in the chat.
func newestOwnerMessageAt(msgs []OwnerMessage) time.Time {
	var newest time.Time
	for _, m := range msgs {
		if m.At.After(newest) {
			newest = m.At
		}
	}
	return newest
}

// quotedSentence finds the one sentence that holds quote as whole consecutive
// words. A quote split across sentences or found in more than one sentence is
// refused.
func quotedSentence(sentences []ownerSentence, quote string) (int, bool) {
	if utf8.RuneCountInString(normalizeSpace(quote)) < 2 {
		return 0, false
	}
	words := quoteWords(quote)
	if len(words) == 0 {
		return 0, false
	}
	match := -1
	for i, s := range sentences {
		if !containsWordPhrase(quoteWords(s.text), words...) {
			continue
		}
		if match >= 0 {
			return 0, false
		}
		match = i
	}
	return match, match >= 0
}
