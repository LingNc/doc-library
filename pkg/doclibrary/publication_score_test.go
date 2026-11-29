package doclibrary

import (
	"context"
	"testing"
)

func TestDedupKeepsMaximumCanonicalRelevance(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	sourceText := "distinctive source paragraph carries a reliable anchor across several carefully chosen words in order and preserves enough meaningful descriptive vocabulary for conservative textual extraction correspondence"
	cfg := Config{Sources: []Source{{ID: "a", Root: root, Publications: []Publication{{PDF: "manual.pdf", Sources: []string{"body.tex"}}}}}, CacheDir: cache}
	lib, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	source := document{file: sourceFile{source: lib.config.Sources[0], doc: "body.tex"}, digest: "source", entry: docEntry{Kind: "source", Text: sourceText}}
	pdfText := sourceText + " distinctive anchor"
	pdf := document{file: sourceFile{source: lib.config.Sources[0], doc: "manual.pdf"}, digest: "pdf", entry: docEntry{Kind: "pdf", Pages: []page{{Number: 1, Width: 600, Height: 800, Blocks: []block{{Text: pdfText, BBox: bbox{60, 80, 500, 120}}}}}}}
	includeBBox := true
	r := Request{Query: "distinctive anchor", Match: "any", Limit: 5, MaxChars: 2000, SnippetChars: 1000, IncludeBBox: &includeBBox}
	index, err := buildCorrespondenceIndex(context.Background(), []document{source, pdf}, nil)
	if err != nil {
		t.Fatal(err)
	}
	results, _, err := lib.searchDocuments(r, []document{source, pdf}, nil, index, &pageState{})
	if err != nil {
		t.Fatal(err)
	}
	matcher, _ := newMatcher(r)
	wantScore := float64(matcher.score(pdfText))
	if len(results) != 1 || results[0].Kind != "source" || results[0].Score != wantScore {
		t.Fatalf("dedup lost the stronger PDF relevance score: want=%v got=%#v", wantScore, results)
	}
}
