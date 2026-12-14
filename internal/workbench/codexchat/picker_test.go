package codexchat

import (
	"strings"
	"testing"
)

func TestParseModelPickerFixtures(t *testing.T) {
	cases := []struct {
		file   string
		cursor int
	}{
		{file: "model-picker.txt", cursor: 1},
		{file: "model-picker-down.txt", cursor: 2},
	}

	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			p, ok := ParseModelPicker(loadScreen(t, tc.file))
			if !ok {
				t.Fatal("ok = false, want a model picker")
			}
			if len(p.Models) != 8 || p.Total != 8 || p.Start != 0 {
				t.Fatalf("models = %d total = %d start = %d, want 8/8/0", len(p.Models), p.Total, p.Start)
			}
			if p.Cursor != tc.cursor {
				t.Errorf("Cursor = %d, want %d", p.Cursor, tc.cursor)
			}
			if got := currentModel(&p); got != "GPT-6.2-Astra" {
				t.Errorf("current = %q, want GPT-6.2-Astra", got)
			}
			if p.Models[0].Label != "GPT-6.2-Sol" {
				t.Errorf("Models[0].Label = %q", p.Models[0].Label)
			}
			if p.Models[0].Description == "" {
				t.Error("Models[0].Description is empty")
			}
			if p.Models[2].Label != "GPT-6.1 Terra" {
				t.Errorf("Models[2].Label = %q", p.Models[2].Label)
			}
			if p.Models[7].Label != "GPT-5.6-Luna" {
				t.Errorf("Models[7].Label = %q", p.Models[7].Label)
			}
		})
	}
}

func TestModelSelectKeys(t *testing.T) {
	p, ok := ParseModelPicker(loadScreen(t, "model-picker.txt"))
	if !ok {
		t.Fatal("ok = false")
	}
	cases := []struct {
		target int
		want   string
	}{
		{0, keyUp + keyEnter},
		{1, keyEnter},
		{2, keyDown + keyEnter},
		{7, strings.Repeat(keyDown, 6) + keyEnter},
		{99, strings.Repeat(keyDown, 6) + keyEnter},
		{-5, keyUp + keyEnter},
	}
	for _, tc := range cases {
		if got := ModelSelectKeys(p, tc.target); got != tc.want {
			t.Errorf("ModelSelectKeys(%d) = %q, want %q", tc.target, got, tc.want)
		}
	}
}

func TestParseEffortPickerFixture(t *testing.T) {
	p, ok := ParseEffortPicker(loadScreen(t, "effort-picker.txt"))
	if !ok {
		t.Fatal("ok = false, want an effort picker")
	}
	if p.Model != "GPT-6.1 Terra" {
		t.Errorf("Model = %q, want GPT-6.1 Terra", p.Model)
	}
	if len(p.Levels) != 5 || p.Total != 5 || p.Start != 0 {
		t.Fatalf("levels = %d total = %d start = %d, want 5/5/0", len(p.Levels), p.Total, p.Start)
	}
	if p.Cursor != 0 {
		t.Errorf("Cursor = %d, want 0", p.Cursor)
	}
	if p.Default != 0 {
		t.Errorf("Default = %d, want 0", p.Default)
	}

	wantLabels := []string{"Low", "Medium", "High", "Extra high", "More reasoning…"}
	for i, want := range wantLabels {
		if p.Levels[i].Label != want {
			t.Errorf("Levels[%d].Label = %q, want %q", i, p.Levels[i].Label, want)
		}
	}
	if !p.Levels[0].Default {
		t.Error("Low should be marked default")
	}
	for i := 1; i < 4; i++ {
		if p.Levels[i].Default {
			t.Errorf("Levels[%d] should not be default", i)
		}
	}
	if !p.Levels[4].More {
		t.Error("More reasoning… should be marked more")
	}
	if p.Levels[0].Description == "" {
		t.Error("Low description is empty")
	}
}

func TestEffortSelectKeys(t *testing.T) {
	p, ok := ParseEffortPicker(loadScreen(t, "effort-picker.txt"))
	if !ok {
		t.Fatal("ok = false")
	}
	cases := []struct {
		target int
		want   string
	}{
		{0, "s"},
		{2, keyDown + keyDown + "s"},
		{4, strings.Repeat(keyDown, 4) + "s"},
		{99, strings.Repeat(keyDown, 4) + "s"},
		{-1, "s"},
	}
	for _, tc := range cases {
		got := EffortSelectKeys(p, tc.target)
		if got != tc.want {
			t.Errorf("EffortSelectKeys(%d) = %q, want %q", tc.target, got, tc.want)
		}
		if strings.Contains(got, keyEnter) {
			t.Errorf("EffortSelectKeys(%d) = %q must not change the global default with Enter", tc.target, got)
		}
	}
}

func TestParseModelPickerClosed(t *testing.T) {
	if _, ok := ParseModelPicker(loadScreen(t, "idle-start.txt")); ok {
		t.Error("ok = true on an idle screen")
	}
	if _, ok := ParseEffortPicker(loadScreen(t, "model-picker.txt")); ok {
		t.Error("effort picker parsed from the model picker")
	}
}

func TestPickerKeysFromScreen(t *testing.T) {
	if got, ok := ModelKeys(loadScreen(t, "model-picker.txt"), 2); !ok || got != keyDown+keyEnter {
		t.Errorf("ModelKeys = %q, %v; want %q", got, ok, keyDown+keyEnter)
	}
	if _, ok := ModelKeys(loadScreen(t, "idle-start.txt"), 0); ok {
		t.Error("ModelKeys reported a picker on an idle screen")
	}
	if got, ok := EffortKeys(loadScreen(t, "effort-picker.txt"), 1); !ok || got != keyDown+"s" {
		t.Errorf("EffortKeys = %q, %v; want %q", got, ok, keyDown+"s")
	}
	if _, ok := EffortKeys(loadScreen(t, "model-picker.txt"), 0); ok {
		t.Error("EffortKeys reported an effort picker on the model picker")
	}
}
