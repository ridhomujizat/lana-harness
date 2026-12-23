package knowledge

import (
	"context"
	"io"
	"io/fs"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/core"
)

// Use the compiler's state table. Raw directories and arbitrary paths do
// not become readable just because the owner can access Knowledge.
func (s *Service) LibrarySources(ctx context.Context) ([]core.LibrarySource, error) {
	_, idx, err := s.open()
	if err != nil {
		return nil, err
	}
	states, err := idx.ListSourceStates("")
	if err != nil {
		return nil, err
	}
	items := make([]core.LibrarySource, 0, len(states))
	for i := len(states) - 1; i >= 0; i-- {
		st := states[i]
		items = append(items, core.LibrarySource{Path: st.Path, Status: st.Status, Updated: st.UpdatedAt})
	}
	return items, nil
}

// FindText serves the reader's quick switcher (spec 96 REQ-KRD-030).
func (s *Service) FindText(ctx context.Context, text string, limit int, sources bool) ([]core.KnowledgeHit, error) {
	_, idx, err := s.open()
	if err != nil {
		return nil, err
	}
	if err := idx.Sync(ctx); err != nil {
		return nil, err
	}
	hits, err := idx.FindText(ctx, text, limit, sources)
	if err != nil {
		return nil, err
	}
	return knowledgeHits(hits), nil
}

const sourceChunk = 64 << 10

func (s *Service) LibrarySource(ctx context.Context, rel string, offset int64) (core.LibraryDocument, error) {
	var doc core.LibraryDocument
	v, idx, err := s.open()
	if err != nil {
		return doc, err
	}
	st, ok, err := idx.GetSourceState(rel)
	if err != nil {
		return doc, err
	}
	if !ok || offset < 0 {
		return doc, fs.ErrNotExist
	}
	f, err := v.OpenSource(rel)
	if err != nil {
		return doc, err
	}
	defer func() { _ = f.Close() }()
	doc.LibrarySource = core.LibrarySource{Path: rel, Status: st.Status, Updated: st.UpdatedAt}
	doc.Error = st.Error
	doc.Pages = []core.KnowledgeBacklink{}
	if !strings.HasSuffix(rel, ".pdf") {
		data := make([]byte, sourceChunk+1)
		n, err := f.ReadAt(data, offset)
		if err != nil && err != io.EOF {
			return doc, err
		}
		if n == 0 && offset != 0 {
			return doc, fs.ErrNotExist
		}
		if n > sourceChunk {
			n = sourceChunk
			for n > sourceChunk-utf8.UTFMax && !utf8.RuneStart(data[n]) {
				n--
			}
			doc.Next = offset + int64(n)
		}
		doc.Text = string(data[:n])
	}
	// A newly saved source can be opened before its pages are indexed.
	if st.Status == stateDone && offset == 0 {
		if err := idx.Sync(ctx); err != nil {
			slog.Warn("knowledge: source links unavailable", "error", err)
			return doc, nil
		}
		_, _, in, err := idx.PageLinks(ctx, rel)
		if err != nil {
			slog.Warn("knowledge: could not read source links", "error", err)
			return doc, nil
		}
		for _, link := range in {
			if link.Kind == "page" {
				doc.Pages = append(doc.Pages, core.KnowledgeBacklink{Path: link.Path, Title: link.Title, Scope: link.Scope})
			}
		}
	}
	return doc, nil
}

func (s *Service) LibraryPDF(rel string) (io.ReadSeekCloser, error) {
	v, idx, err := s.open()
	if err != nil {
		return nil, err
	}
	if _, ok, err := idx.GetSourceState(rel); err != nil || !ok || !strings.HasSuffix(rel, ".pdf") {
		return nil, fs.ErrNotExist
	}
	f, err := v.OpenSource(rel)
	if err != nil {
		return nil, err
	}
	var header [5]byte
	if _, err := f.ReadAt(header[:], 0); err != nil || string(header[:]) != "%PDF-" {
		_ = f.Close()
		return nil, fs.ErrNotExist
	}
	return f, nil
}

func (s *Service) WikiRules() (core.WikiRules, error) {
	v, _, err := s.open()
	if err != nil {
		return core.WikiRules{}, err
	}
	return v.WikiRules()
}

func (s *Service) SaveWikiRules(in core.WikiRules) (core.WikiRules, error) {
	v, _, err := s.open()
	if err != nil {
		return core.WikiRules{}, err
	}
	saved, err := v.SaveWikiRules(in)
	if err == nil && saved.Revision != in.Revision {
		if logErr := v.AppendLog(s.now(), "Owner updated wiki rules", nil); logErr != nil {
			slog.Warn("knowledge: could not log rules change", "error", logErr)
		}
	}
	return saved, err
}
