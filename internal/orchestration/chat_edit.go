package orchestration

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// The words of the plan edits that code can read safely, in English and
// Indonesian. Anything else gets a question back, never a new step.
var (
	editVerbs = map[string]string{
		"add": "add", "tambah": "add", "tambahkan": "add", "tambahin": "add",
		"remove": "remove", "delete": "remove", "hapus": "remove", "hapuskan": "remove",
		"skip": "skip", "lewati": "skip", "lewatkan": "skip",
	}
	editPlaces = map[string]string{
		"parallel": "add_parallel", "paralel": "add_parallel",
		"before": "add_before", "sebelum": "add_before",
		"after": "add_after", "sesudah": "add_after", "setelah": "add_after",
	}
	politeWords  = []string{"please", "tolong", "mohon", "coba", "kindly", "also", "juga"}
	fillerWords  = []string{"langkah", "step", "steps", "the", "a", "an", "this", "that", "ini", "itu", "yang", "terpilih", "selected", "tugas", "node"}
	stepWords    = []string{"langkah", "step", "steps"}
	joinWords    = []string{"dan", "lalu", "kemudian", "serta", "and", "then", "plus"}
	besideWords  = []string{"with", "to", "dengan", "beside"}
	reviewWords  = []string{"review", "reviewer", "tinjauan", "peninjauan"}
	placeFillers = []string{"in", "secara", "di", "dalam", "yang", "right", "tepat"}
)

// chatEdits reads a plan change from the text of the owner. nodeID is the step
// that the owner selected, or empty for the whole task.
func (t *Task) chatEdits(nodeID, text string) ([]PlanEdit, error) {
	unclear := func(format string, args ...any) ([]PlanEdit, error) {
		question := fmt.Sprintf(format, args...)
		targets := []StepRef{}
		for _, n := range t.Plan.Nodes {
			if !n.engineStep() {
				targets = append(targets, StepRef{ID: n.ID, Title: cmp.Or(n.Title, n.ID), Note: string(n.State)})
			}
		}
		return nil, codedErr(ErrInvalidInput, "edit_unclear", question, map[string]any{"question": question, "targets": targets})
	}
	target := -1
	if nodeID = strings.TrimSpace(nodeID); nodeID != "" {
		if target = findNodeIndex(t.Plan.Nodes, nodeID); target < 0 {
			return unclear("The step you selected is no longer in the plan. Which step do you mean?")
		}
	}
	words := strings.Fields(text)
	low := make([]string, len(words))
	for i, w := range words {
		low[i] = strings.Trim(strings.ToLower(w), ".,;:!?\"'“”‘’()")
	}
	start := 0
	for start < len(low) && slices.Contains(politeWords, low[start]) {
		start++
	}
	verb := ""
	if start < len(low) {
		verb = editVerbs[low[start]]
	}
	if verb == "" || strings.HasSuffix(strings.TrimSpace(text), "?") {
		return unclear("What should change in the plan? You can add a step before, after or beside another one, remove a step or skip it.")
	}
	for i := start + 1; i < len(low); i++ {
		if editVerbs[low[i]] != "" && (slices.Contains(joinWords, low[i-1]) || strings.ContainsAny(words[i-1][len(words[i-1])-1:], ".,;")) {
			return unclear("This holds more than one change. Which one comes first?")
		}
	}
	rest, restLow := words[start+1:], low[start+1:]

	// about finds the step that the words name, or the selected one without a name.
	about := func(words, low []string) (int, bool) {
		for len(low) > 0 && slices.Contains(fillerWords, low[0]) {
			words, low = words[1:], low[1:]
		}
		for len(low) > 0 && slices.Contains(fillerWords, low[len(low)-1]) {
			words, low = words[:len(words)-1], low[:len(low)-1]
		}
		if len(low) == 0 {
			return target, target >= 0
		}
		name, found := plainWords(strings.Join(words, " ")), -1
		for i, n := range t.Plan.Nodes {
			if n.engineStep() {
				continue
			}
			if plainWords(n.ID) != name && plainWords(n.Title) != name && (n.Kind != "review" || len(low) != 1 || !slices.Contains(reviewWords, low[0])) {
				continue
			}
			if found >= 0 {
				return -1, false
			}
			found = i
		}
		return found, found >= 0 && (target < 0 || target == found)
	}

	if verb != "add" {
		i, ok := about(rest, restLow)
		if !ok {
			return unclear("Which step do you want to %s?", verb)
		}
		return []PlanEdit{{Op: verb, NodeID: t.Plan.Nodes[i].ID}}, nil
	}

	op, what, whatLow := "add_after", rest, restLow
	if at := slices.IndexFunc(restLow, func(w string) bool { return editPlaces[w] != "" }); at >= 0 {
		op = editPlaces[restLow[at]]
		beside, besideLow := rest[at+1:], restLow[at+1:]
		what, whatLow = rest[:at], restLow[:at]
		if op == "add_parallel" {
			if j := slices.IndexFunc(besideLow, func(w string) bool { return slices.Contains(besideWords, w) }); j < 0 {
				what, whatLow = slices.Concat(what, beside), slices.Concat(whatLow, besideLow)
				beside, besideLow = nil, nil
			} else {
				what, whatLow = slices.Concat(what, beside[:j]), slices.Concat(whatLow, besideLow[:j])
				beside, besideLow = beside[j+1:], besideLow[j+1:]
			}
		}
		i, ok := about(beside, besideLow)
		if !ok {
			return unclear("Next to which step should the new one go?")
		}
		target = i
	}
	for len(whatLow) > 0 && slices.Contains(fillerWords, whatLow[0]) {
		what, whatLow = what[1:], whatLow[1:]
	}
	for len(whatLow) > 0 && slices.Contains(placeFillers, whatLow[len(whatLow)-1]) {
		what, whatLow = what[:len(what)-1], whatLow[:len(whatLow)-1]
	}
	title := []rune(strings.Trim(strings.Join(what, " "), ".,;: "))
	if len(title) == 0 {
		return unclear("What should the new step do?")
	}
	if slices.ContainsFunc(whatLow, func(w string) bool { return slices.Contains(stepWords, w) }) {
		return unclear("Do you want a new step, or should the assignment of an existing step change?")
	}
	step := &ActivationStep{Title: capRunes(strings.ToUpper(string(title[:1]))+string(title[1:]), 72), Goal: strings.TrimSpace(text)}
	edit := PlanEdit{Op: op, Step: step}
	if target >= 0 {
		n := t.Plan.Nodes[target]
		edit.NodeID = n.ID
		where := map[string]string{"add_before": "before", "add_after": "after", "add_parallel": "beside"}[op]
		step.Goal += fmt.Sprintf("\n\nThe owner wants this %s the step %q, whose assignment is: %s", where, n.Title, capRunes(n.Goal, 1500))
	}
	return []PlanEdit{edit}, nil
}
