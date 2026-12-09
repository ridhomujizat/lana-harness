package usage

import "strings"

// Price is a model's rates in USD per million tokens. Fast mode has already
// been applied: every rate is the effective one.
type Price struct {
	Input        float64
	Output       float64
	CacheRead    float64
	CacheWrite5m float64
	CacheWrite1h float64
}

// priceEntry is one key of the built-in table. Cache writes are derived from
// the input rate (1.25x for 5m, 2x for 1h) unless the entry overrides them.
type priceEntry struct {
	key          string
	input        float64
	output       float64
	cacheRead    float64
	cacheWrite5m float64
	cacheWrite1h float64
}

// priceTable is the built-in price table of REQ-USG-009.
var priceTable = []priceEntry{
	{key: "claude-fable-5-2", input: 8, output: 40, cacheRead: 0.20, cacheWrite5m: 10, cacheWrite1h: 16},
	{key: "claude-mythos-5-2", input: 8, output: 40, cacheRead: 0.20, cacheWrite5m: 10, cacheWrite1h: 16},
	{key: "claude-fable-5-1", input: 10, output: 50, cacheRead: 0.25},
	{key: "claude-mythos-5-1", input: 10, output: 50, cacheRead: 0.25},
	{key: "claude-fable-5", input: 10, output: 50, cacheRead: 1.00},
	{key: "claude-opus-5-5", input: 4, output: 20, cacheRead: 0.20},
	{key: "claude-opus-5", input: 5, output: 25, cacheRead: 0.50},
	{key: "claude-opus-4-8", input: 5, output: 25, cacheRead: 0.50},
	{key: "claude-opus-4-7", input: 5, output: 25, cacheRead: 0.50},
	{key: "claude-opus-4-6", input: 5, output: 25, cacheRead: 0.50},
	{key: "claude-opus-4-5", input: 5, output: 25, cacheRead: 0.50},
	{key: "claude-opus-4-1", input: 15, output: 75, cacheRead: 1.50},
	{key: "claude-opus-4", input: 15, output: 75, cacheRead: 1.50},
	{key: "claude-sonnet-5-5", input: 2, output: 10, cacheRead: 0.10},
	{key: "claude-sonnet-5", input: 2, output: 10, cacheRead: 0.20},
	{key: "claude-sonnet-4-6", input: 3, output: 15, cacheRead: 0.30},
	{key: "claude-sonnet-4-5", input: 3, output: 15, cacheRead: 0.30},
	{key: "claude-sonnet-4", input: 3, output: 15, cacheRead: 0.30},
	{key: "claude-haiku-5-5", input: 0.10, output: 0.50, cacheRead: 0.01},
	{key: "claude-haiku-4-5", input: 1, output: 5, cacheRead: 0.10},
	{key: "claude-3-5-haiku", input: 0.80, output: 4, cacheRead: 0.08},
	{key: "deepseek-v4.1-flash", input: 0.30, output: 1.20, cacheRead: 0.006, cacheWrite5m: 0.30, cacheWrite1h: 0.30},
	{key: "deepseek-v4-flash", input: 0.30, output: 1.20, cacheRead: 0.006, cacheWrite5m: 0.30, cacheWrite1h: 0.30},
	{key: "deepseek-flash", input: 0.30, output: 1.20, cacheRead: 0.006, cacheWrite5m: 0.30, cacheWrite1h: 0.30},
	// Command Code rates (REQ-USG-015), not DeepSeek's: a call to a provider
	// of kind commandcode bills DeepSeek Flash at these rates.
	{key: "commandcode/deepseek/deepseek-v4.1-flash", input: 0.15, output: 0.60, cacheRead: 0.003, cacheWrite5m: 0.15, cacheWrite1h: 0.15},
	{key: "commandcode/deepseek/deepseek-v4-flash", input: 0.15, output: 0.60, cacheRead: 0.003, cacheWrite5m: 0.15, cacheWrite1h: 0.15},
	{key: "commandcode/deepseek-v4.1-flash", input: 0.15, output: 0.60, cacheRead: 0.003, cacheWrite5m: 0.15, cacheWrite1h: 0.15},
	{key: "commandcode/deepseek-v4-flash", input: 0.15, output: 0.60, cacheRead: 0.003, cacheWrite5m: 0.15, cacheWrite1h: 0.15},
}

// fastModels are the keys whose every rate doubles in fast mode.
var fastModels = map[string]bool{
	"claude-opus-5-5":   true,
	"claude-opus-5":     true,
	"claude-fable-5-2":  true,
	"claude-mythos-5-2": true,
}

// PriceFor returns the effective price of a model id, after stripping a
// trailing date suffix and after doubling fast rates. It returns false for a
// model with no built-in price.
//
// The longest matching key wins, so "claude-opus-4-1" beats "claude-opus-4".
// When no key matches the whole id, the last path segment after the final "/"
// is tried, so "deepseek/deepseek-v4-flash" prices as "deepseek-v4-flash".
func PriceFor(model string, fast bool) (Price, bool) {
	if price, ok := priceForID(stripDateSuffix(model), fast); ok {
		return price, true
	}
	if slash := strings.LastIndexByte(model, '/'); slash >= 0 {
		return priceForID(stripDateSuffix(model[slash+1:]), fast)
	}
	return Price{}, false
}

// priceForID looks up one id in the built-in table.
func priceForID(id string, fast bool) (Price, bool) {
	var best *priceEntry
	for i := range priceTable {
		entry := &priceTable[i]
		if id != entry.key && !strings.HasPrefix(id, entry.key+"-") {
			continue
		}
		if best == nil || len(entry.key) > len(best.key) {
			best = entry
		}
	}
	if best == nil {
		return Price{}, false
	}
	price := Price{
		Input:        best.input,
		Output:       best.output,
		CacheRead:    best.cacheRead,
		CacheWrite5m: best.cacheWrite5m,
		CacheWrite1h: best.cacheWrite1h,
	}
	if price.CacheWrite5m == 0 {
		price.CacheWrite5m = best.input * 1.25
	}
	if price.CacheWrite1h == 0 {
		price.CacheWrite1h = best.input * 2
	}
	if fast && fastModels[best.key] {
		price.Input *= 2
		price.Output *= 2
		price.CacheRead *= 2
		price.CacheWrite5m *= 2
		price.CacheWrite1h *= 2
	}
	return price, true
}

// stripDateSuffix removes a trailing -YYYYMMDD from a model id.
func stripDateSuffix(id string) string {
	dash := strings.LastIndexByte(id, '-')
	if dash < 0 || len(id)-dash-1 != 8 {
		return id
	}
	for _, c := range id[dash+1:] {
		if c < '0' || c > '9' {
			return id
		}
	}
	return id[:dash]
}

// TableCost returns the USD cost of input, cache read and output tokens at the
// built-in table's default (non-fast) rates, and false when the model has no
// price.
func TableCost(model string, input, cacheRead, output int64) (float64, bool) {
	price, ok := PriceFor(model, false)
	if !ok {
		return 0, false
	}
	return (float64(input)*price.Input +
		float64(cacheRead)*price.CacheRead +
		float64(output)*price.Output) / 1e6, true
}

// costUSD prices one call at the given rates. Reasoning tokens are charged at
// the output rate.
func costUSD(p Price, input, cacheRead, cacheWrite5m, cacheWrite1h, output, reasoning int64) float64 {
	return (float64(input)*p.Input +
		float64(cacheRead)*p.CacheRead +
		float64(cacheWrite5m)*p.CacheWrite5m +
		float64(cacheWrite1h)*p.CacheWrite1h +
		float64(output+reasoning)*p.Output) / 1e6
}
