package agychat

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// pickerTestLines reads a rendered screen fixture and splits it into rows, the
// way the screen mirror returns them.
func pickerTestLines(t *testing.T, name string) []string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "screens", name))
	if err != nil {
		t.Fatalf("read screen %s: %v", name, err)
	}
	return strings.Split(string(body), "\n")
}

func TestParseModelPickerFixtures(t *testing.T) {
	labels := []string{
		"Gemini 4 Neon",
		"Gemini 4 Carbon",
		"Gemini 4 Hydrogen",
		"Orchestrator",
		"Claude Opus 5.5",
		"Claude Sonnet 5.5",
	}
	models := func(current int) []PickerModel {
		out := make([]PickerModel, len(labels))
		for i, label := range labels {
			out[i] = PickerModel{Label: label, Current: i == current}
		}
		return out
	}
	visible := func(names ...string) []PickerModel {
		out := make([]PickerModel, len(names))
		for i, name := range names {
			out[i] = PickerModel{Label: name, Current: name == "Gemini 4 Neon"}
		}
		return out
	}

	cases := []struct {
		name    string
		fixture string
		ok      bool
		models  []PickerModel
		start   int
		total   int
		cursor  int
		efforts []string
		effort  string
	}{
		{
			name:    "neon",
			fixture: "model-picker-neon.txt",
			ok:      true,
			models:  models(0),
			total:   6,
			cursor:  0,
			efforts: []string{"low", "medium", "high", "xhigh"},
			effort:  "xhigh",
		},
		{
			name:    "carbon",
			fixture: "model-picker-carbon.txt",
			ok:      true,
			models:  models(0),
			total:   6,
			cursor:  1,
			efforts: []string{"low", "medium", "high"},
			effort:  "medium",
		},
		{
			name:    "hydrogen",
			fixture: "model-picker-hydrogen.txt",
			ok:      true,
			models:  models(0),
			total:   6,
			cursor:  2,
			efforts: []string{"low", "medium", "high", "xhigh"},
			effort:  "medium",
		},
		{
			name:    "orchestrator",
			fixture: "model-picker-orchestrator.txt",
			ok:      true,
			models:  models(0),
			total:   6,
			cursor:  3,
		},
		{
			name:    "sonnet",
			fixture: "model-picker-sonnet.txt",
			ok:      true,
			models:  models(0),
			total:   6,
			cursor:  5,
			efforts: []string{"low", "medium", "high"},
			effort:  "medium",
		},
		{
			name:    "sonnet low",
			fixture: "model-picker-sonnet-low.txt",
			ok:      true,
			models:  models(0),
			total:   6,
			cursor:  5,
			efforts: []string{"low", "medium", "high"},
			effort:  "low",
		},
		{
			name:    "short neon",
			fixture: "model-picker-short-0.txt",
			ok:      true,
			models:  visible("Gemini 4 Neon", "Gemini 4 Carbon", "Gemini 4 Hydrogen", "Orchestrator"),
			total:   6,
			cursor:  0,
			efforts: []string{"low", "medium", "high", "xhigh"},
			effort:  "xhigh",
		},
		{
			name:    "short carbon",
			fixture: "model-picker-short-1.txt",
			ok:      true,
			models:  visible("Gemini 4 Neon", "Gemini 4 Carbon", "Gemini 4 Hydrogen", "Orchestrator"),
			total:   6,
			cursor:  1,
			efforts: []string{"low", "medium", "high"},
			effort:  "medium",
		},
		{
			name:    "short hydrogen",
			fixture: "model-picker-short-2.txt",
			ok:      true,
			models:  visible("Gemini 4 Neon", "Gemini 4 Carbon", "Gemini 4 Hydrogen", "Orchestrator"),
			total:   6,
			cursor:  2,
			efforts: []string{"low", "medium", "high", "xhigh"},
			effort:  "medium",
		},
		{
			name:    "short orchestrator",
			fixture: "model-picker-short-3.txt",
			ok:      true,
			models:  visible("Gemini 4 Neon", "Gemini 4 Carbon", "Gemini 4 Hydrogen", "Orchestrator", "Claude Opus 5.5"),
			total:   6,
			cursor:  3,
		},
		{
			name:    "short opus",
			fixture: "model-picker-short-4.txt",
			ok:      true,
			models:  visible("Gemini 4 Carbon", "Gemini 4 Hydrogen", "Orchestrator", "Claude Opus 5.5"),
			start:   1,
			total:   6,
			cursor:  4,
			efforts: []string{"low", "medium", "high"},
			effort:  "medium",
		},
		{
			name:    "short sonnet",
			fixture: "model-picker-short-5.txt",
			ok:      true,
			models:  visible("Gemini 4 Hydrogen", "Orchestrator", "Claude Opus 5.5", "Claude Sonnet 5.5"),
			start:   2,
			total:   6,
			cursor:  5,
			efforts: []string{"low", "medium", "high"},
			effort:  "medium",
		},
		{name: "closed", fixture: "model-picker-closed.txt", ok: false},
		{name: "autocomplete", fixture: "model-command-typed.txt", ok: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			picker, ok := ParseModelPicker(pickerTestLines(t, tc.fixture))
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v", ok, tc.ok)
			}
			if !tc.ok {
				return
			}
			if !reflect.DeepEqual(picker.Models, tc.models) {
				t.Fatalf("models = %+v, want %+v", picker.Models, tc.models)
			}
			if picker.Start != tc.start {
				t.Fatalf("start = %d, want %d", picker.Start, tc.start)
			}
			if picker.Total != tc.total {
				t.Fatalf("total = %d, want %d", picker.Total, tc.total)
			}
			if picker.Cursor != tc.cursor {
				t.Fatalf("cursor = %d, want %d", picker.Cursor, tc.cursor)
			}
			if !reflect.DeepEqual(picker.Efforts, tc.efforts) {
				t.Fatalf("efforts = %v, want %v", picker.Efforts, tc.efforts)
			}
			if picker.Effort != tc.effort {
				t.Fatalf("effort = %q, want %q", picker.Effort, tc.effort)
			}
		})
	}
}

func TestParseModelPickerHandBuilt(t *testing.T) {
	picker := []string{
		"Switch Model",
		"",
		"  Search:",
		"          ────────────────────",
		"",
		"> Model A",
		"  Model B     (current)",
		"",
		"Keyboard: ↑/↓ Navigate  ←/→ Effort  enter Select  esc Go Back",
	}
	got, ok := ParseModelPicker(picker)
	if !ok {
		t.Fatal("ok = false, want true")
	}
	want := []PickerModel{{Label: "Model A"}, {Label: "Model B", Current: true}}
	if !reflect.DeepEqual(got.Models, want) {
		t.Fatalf("models = %+v, want %+v", got.Models, want)
	}
	if got.Cursor != 0 || got.Efforts != nil || got.Effort != "" {
		t.Fatalf("picker = %+v, want cursor 0 without efforts", got)
	}

	// Without the "esc Go Back" hint the picker is not open.
	noHint := picker[:len(picker)-1]
	if _, ok := ParseModelPicker(noHint); ok {
		t.Fatal("ok = true without the picker hint")
	}
}

func TestParseModelPickerSliderWithoutLevels(t *testing.T) {
	lines := []string{
		"Switch Model",
		"  Search:",
		"          ────────────────────",
		"",
		"> Model A",
		"",
		"  Effort  ◂      ●━━━━━━━━━━◉      ▸",
		"",
		"Keyboard: esc Go Back",
	}
	picker, ok := ParseModelPicker(lines)
	if !ok {
		t.Fatal("ok = false, want true")
	}
	if picker.Efforts != nil || picker.Effort != "" {
		t.Fatalf("efforts = %v effort = %q, want none without labels", picker.Efforts, picker.Effort)
	}
}
