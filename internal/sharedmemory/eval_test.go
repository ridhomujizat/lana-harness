package sharedmemory

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/internal/knowledge"
)

// TestRecallEval runs only against explicitly supplied local files. Never
// print prompts, note text, file names or absolute paths in the report.
func TestRecallEval(t *testing.T) {
	dir, labels := os.Getenv("LANA_EVAL_NOTES"), os.Getenv("LANA_EVAL_QUERIES")
	if dir == "" || labels == "" {
		t.Skip("set LANA_EVAL_NOTES and LANA_EVAL_QUERIES")
	}
	data, err := os.ReadFile(labels)
	if err != nil {
		t.Fatal(err)
	}
	type sample struct{ want, query string }
	var samples []sample
	positive, negative := 0, 0
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		want, q, ok := strings.Cut(line, "\t")
		if !ok || q == "" || want == "" {
			t.Fatal("expected a note stem or -, tab and query")
		}
		if want == "-" {
			negative++
		} else {
			positive++
		}
		samples = append(samples, sample{want, q})
	}
	tmp := t.TempDir()
	wiki := filepath.Join(tmp, "wiki")
	if err := os.Mkdir(wiki, 0700); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var indexTokens, count int
	for _, f := range files {
		if !f.Type().IsRegular() || strings.HasPrefix(f.Name(), ".") || !strings.HasSuffix(f.Name(), ".md") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.EqualFold(f.Name(), "MEMORY.md") {
			indexTokens = agenthome.EstimateTokens(string(raw))
			continue
		}
		if err := os.WriteFile(filepath.Join(wiki, f.Name()), raw, 0600); err != nil {
			t.Fatal(err)
		}
		count++
	}
	var missing int
	for _, s := range samples {
		if s.want != "-" {
			if _, err := os.Stat(filepath.Join(wiki, s.want+".md")); err != nil {
				// The importer can exclude sensitive notes. Keep the query
				// in the denominator and count it as a miss.
				missing++
			}
		}
	}
	t.Logf("missing reference notes=%d", missing)
	start := time.Now()
	idx, err := knowledge.OpenIndex(filepath.Join(tmp, "eval.db"), tmp)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	if err := idx.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	cold := time.Since(start)
	notes, err := Load(wiki)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("files=%d descriptions=%d index_est_tokens=%d sqlite_build=%v", count, len(notes), indexTokens, cold)
	for _, mode := range []string{"Recall", "BM25", "Catalog", "Catalog+load"} {
		var latency []time.Duration
		var first, top, falseHits, tokens, nonempty, maxTokens int
		var misses []int
		for round := range 10 {
			for i, s := range samples {
				start := time.Now()
				var hits []Note
				if mode == "Catalog" || mode == "Catalog+load" {
					corpus := notes
					if mode == "Catalog+load" {
						corpus, err = Load(wiki)
						if err != nil {
							t.Fatal(err)
						}
					}
					hits = Rank(s.query, corpus)
				} else {
					var found []knowledge.Hit
					if mode == "Recall" {
						found, err = idx.Recall(t.Context(), s.query, 3, []string{knowledge.ScopeShared}, "")
					} else {
						found, err = idx.Search(t.Context(), knowledge.Query{Text: s.query, Kind: "page", Limit: 3})
					}
					if err != nil {
						t.Fatal(err)
					}
					for _, h := range found {
						desc := h.Description
						if desc == "" {
							desc = h.Snippet
						}
						hits = append(hits, Note{Name: filepath.Base(h.Path), Description: desc})
					}
				}
				rendered := Render(hits)
				latency = append(latency, time.Since(start))
				if round != 0 {
					continue
				}
				n := agenthome.EstimateTokens(rendered)
				maxTokens = max(maxTokens, n)
				tokens += n
				if len(hits) > 0 {
					nonempty++
				}
				if s.want == "-" {
					if len(hits) > 0 {
						falseHits++
					}
					continue
				}
				match := false
				for j, h := range hits {
					if h.Name == s.want+".md" {
						if j == 0 {
							first++
						}
						top++
						match = true
						break
					}
				}
				if !match {
					misses = append(misses, i+1)
				}
			}
		}
		sort.Slice(latency, func(i, j int) bool { return latency[i] < latency[j] })
		t.Logf("%s top1=%d/%d top3=%d/%d false_hits=%d/%d mean_est_tokens=%d nonempty_mean=%d peak=%d p50=%v p95=%v misses=%v", mode, first, positive, top, positive, falseHits, negative, tokens/len(samples), tokens/max(nonempty, 1), maxTokens, latency[len(latency)/2], latency[len(latency)*95/100], misses)
	}
}
