package codexchat

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
)

// idPattern is a canonical UUID: 8-4-4-4-12 hex digits, case-insensitive.
var idPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// maxDateDirs bounds how many day folders Locate scans, newest first: about two
// years of conversations.
const maxDateDirs = 730

// ValidID reports whether id may name a Codex conversation.
func ValidID(id string) bool {
	return idPattern.MatchString(id)
}

// Locate finds the rollout file of the conversation id under codexHome. Codex
// writes each conversation to sessions/YYYY/MM/DD/rollout-<ts>-<id>.jsonl, so
// Locate walks the day folders newest first and stops at the first match
// (spec 88 REQ-WCX-005).
func Locate(codexHome, id string) (path string, ok bool) {
	if codexHome == "" || !ValidID(id) {
		return "", false
	}
	days := sessionDayDirs(filepath.Join(codexHome, "sessions"))
	pattern := "rollout-*-" + id + ".jsonl"
	for i, dir := range days {
		if i >= maxDateDirs {
			break
		}
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil || len(matches) == 0 {
			continue
		}
		sort.Strings(matches)
		return matches[len(matches)-1], true
	}
	return "", false
}

// sessionDayDirs returns every sessions/YYYY/MM/DD folder below root, newest
// first. Names that are not fixed-width digits are ignored, so a stray file or
// folder cannot be mistaken for a date.
func sessionDayDirs(root string) []string {
	years, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var days []string
	for _, year := range years {
		if !year.IsDir() || !isDigits(year.Name(), 4) {
			continue
		}
		yearDir := filepath.Join(root, year.Name())
		months, err := os.ReadDir(yearDir)
		if err != nil {
			continue
		}
		for _, month := range months {
			if !month.IsDir() || !isDigits(month.Name(), 2) {
				continue
			}
			monthDir := filepath.Join(yearDir, month.Name())
			ds, err := os.ReadDir(monthDir)
			if err != nil {
				continue
			}
			for _, d := range ds {
				if !d.IsDir() || !isDigits(d.Name(), 2) {
					continue
				}
				days = append(days, filepath.Join(monthDir, d.Name()))
			}
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(days)))
	return days
}

// isDigits reports whether s is exactly n ASCII digits.
func isDigits(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
