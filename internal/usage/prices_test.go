package usage

import (
	"math"
	"testing"
)

func almostEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-12
}

func TestPriceForLookup(t *testing.T) {
	tests := []struct {
		model string
		want  Price
	}{
		{model: "claude-opus-4-6", want: Price{Input: 5, Output: 25, CacheRead: 0.50, CacheWrite5m: 6.25, CacheWrite1h: 10}},
		{model: "claude-haiku-4-5-20251001", want: Price{Input: 1, Output: 5, CacheRead: 0.10, CacheWrite5m: 1.25, CacheWrite1h: 2}},
		{model: "claude-opus-4-1-20250805", want: Price{Input: 15, Output: 75, CacheRead: 1.50, CacheWrite5m: 18.75, CacheWrite1h: 30}},
		{model: "claude-fable-5-2", want: Price{Input: 8, Output: 40, CacheRead: 0.20, CacheWrite5m: 10, CacheWrite1h: 16}},
	}
	for _, tt := range tests {
		got, ok := PriceFor(tt.model, false)
		if !ok {
			t.Fatalf("PriceFor(%q) not found", tt.model)
		}
		if !almostEqual(got.Input, tt.want.Input) || !almostEqual(got.Output, tt.want.Output) ||
			!almostEqual(got.CacheRead, tt.want.CacheRead) ||
			!almostEqual(got.CacheWrite5m, tt.want.CacheWrite5m) ||
			!almostEqual(got.CacheWrite1h, tt.want.CacheWrite1h) {
			t.Fatalf("PriceFor(%q) = %+v, want %+v", tt.model, got, tt.want)
		}
	}
}

func TestPriceForFastDoublesOnlySomeModels(t *testing.T) {
	opus, ok := PriceFor("claude-opus-5-5", true)
	if !ok {
		t.Fatal("opus-5-5 not found")
	}
	if !almostEqual(opus.Input, 8) || !almostEqual(opus.Output, 40) || !almostEqual(opus.CacheRead, 0.4) ||
		!almostEqual(opus.CacheWrite5m, 10) || !almostEqual(opus.CacheWrite1h, 16) {
		t.Fatalf("fast opus-5-5 = %+v", opus)
	}
	sonnet, ok := PriceFor("claude-sonnet-5", true)
	if !ok {
		t.Fatal("sonnet-5 not found")
	}
	if !almostEqual(sonnet.Input, 2) || !almostEqual(sonnet.Output, 10) || !almostEqual(sonnet.CacheRead, 0.2) {
		t.Fatalf("fast sonnet-5 = %+v", sonnet)
	}
}

func TestPriceForDeepSeek(t *testing.T) {
	want := Price{Input: 0.30, Output: 1.20, CacheRead: 0.006, CacheWrite5m: 0.30, CacheWrite1h: 0.30}
	for _, model := range []string{
		"deepseek-flash",
		"deepseek/deepseek-v4-flash",
		"deepseek-v4.1-flash-20260101",
	} {
		got, ok := PriceFor(model, false)
		if !ok {
			t.Fatalf("PriceFor(%q) not found", model)
		}
		if !almostEqual(got.Input, want.Input) || !almostEqual(got.Output, want.Output) ||
			!almostEqual(got.CacheRead, want.CacheRead) ||
			!almostEqual(got.CacheWrite5m, want.CacheWrite5m) ||
			!almostEqual(got.CacheWrite1h, want.CacheWrite1h) {
			t.Fatalf("PriceFor(%q) = %+v, want %+v", model, got, want)
		}
	}
}

// TestPriceForCommandCodeDeepSeek covers the Command Code rates of
// REQ-USG-015: the full commandcode id prices lower than DeepSeek's own, and
// the same model without the provider path keeps the last-segment fallback.
func TestPriceForCommandCodeDeepSeek(t *testing.T) {
	want := Price{Input: 0.15, Output: 0.60, CacheRead: 0.003, CacheWrite5m: 0.15, CacheWrite1h: 0.15}
	for _, model := range []string{
		"commandcode/deepseek/deepseek-v4.1-flash",
		"commandcode/deepseek/deepseek-v4-flash",
		"commandcode/deepseek-v4.1-flash",
		"commandcode/deepseek-v4-flash",
	} {
		got, ok := PriceFor(model, false)
		if !ok {
			t.Fatalf("PriceFor(%q) not found", model)
		}
		if !almostEqual(got.Input, want.Input) || !almostEqual(got.Output, want.Output) ||
			!almostEqual(got.CacheRead, want.CacheRead) ||
			!almostEqual(got.CacheWrite5m, want.CacheWrite5m) ||
			!almostEqual(got.CacheWrite1h, want.CacheWrite1h) {
			t.Fatalf("PriceFor(%q) = %+v, want %+v", model, got, want)
		}
	}
	// Without the commandcode provider path, the last segment falls back to
	// DeepSeek's own rate.
	deepseek, ok := PriceFor("deepseek/deepseek-v4.1-flash", false)
	if !ok || !almostEqual(deepseek.Input, 0.30) || !almostEqual(deepseek.Output, 1.20) {
		t.Fatalf("PriceFor(deepseek/deepseek-v4.1-flash) = %+v, want DeepSeek's 0.30/1.20", deepseek)
	}
}

// TestTableCost covers the input, cache read and output arithmetic at the
// default rates.
func TestTableCost(t *testing.T) {
	cost, ok := TableCost("commandcode/deepseek/deepseek-v4.1-flash", 1_000_000, 2_000_000, 500_000)
	if !ok {
		t.Fatal("TableCost did not price the commandcode model")
	}
	// 1M input at 0.15, 2M cache read at 0.003, 0.5M output at 0.60.
	if !almostEqual(cost, 0.15+0.006+0.30) {
		t.Fatalf("TableCost = %v, want 0.456", cost)
	}
	if _, ok := TableCost("unknown-model", 1, 1, 1); ok {
		t.Fatal("TableCost priced an unknown model")
	}
}

func TestPriceForUnknownModel(t *testing.T) {
	if _, ok := PriceFor("gemini-3.8-flash-n", false); ok {
		t.Fatal("gemini must not have a built-in price")
	}
	if _, ok := PriceFor("", false); ok {
		t.Fatal("empty model must not have a price")
	}
}

func TestPriceForLongestPrefixWins(t *testing.T) {
	opus41, _ := PriceFor("claude-opus-4-1", false)
	opus4, _ := PriceFor("claude-opus-4", false)
	if !almostEqual(opus41.Input, 15) || !almostEqual(opus4.Input, 15) {
		t.Fatalf("opus prices = %+v / %+v", opus41, opus4)
	}
	// Both base keys share a rate, so compare a pair that differs: opus-4-6
	// (5/25) must beat opus-4 (15/75).
	opus46, _ := PriceFor("claude-opus-4-6-20260101", false)
	if !almostEqual(opus46.Input, 5) || !almostEqual(opus46.Output, 25) {
		t.Fatalf("opus-4-6 = %+v, want 5/25", opus46)
	}
}
