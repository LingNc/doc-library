package doclibrary

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTextCorrespondenceUsesLongUniqueAnchors(t *testing.T) {
	text := "distinctive source paragraph carries a reliable anchor across several carefully chosen words in order and preserves enough meaningful descriptive vocabulary for conservative textual extraction correspondence"
	sourceConfig := Source{ID: "manual", Publications: []Publication{{PDF: "manual.pdf", Sources: []string{"*.tex"}}}}
	source := document{file: sourceFile{source: sourceConfig, doc: "body.tex"}, entry: docEntry{Kind: "source", Text: text}}
	pdf := document{file: sourceFile{source: sourceConfig, doc: "manual.pdf"}, entry: docEntry{Kind: "pdf", Pages: []page{{Number: 17, Width: 600, Height: 800, Blocks: []block{{Text: text + ".", BBox: bbox{60, 80, 500, 120}}}}}}}
	links := textCorrespondence(source, pdf)
	if len(links) != 1 || links[0].page != 17 || links[0].sourceStart != 1 || links[0].sourceEnd != 1 {
		t.Fatalf("long anchor not linked: %#v", links)
	}
	pdf.entry.Pages[0].Blocks[0].Text = "source paragraph carries a reliable anchor"
	if got := textCorrespondence(source, pdf); len(got) != 0 {
		t.Fatalf("short/common text created correspondence: %#v", got)
	}
	duplicate := source
	duplicate.file.doc = "other.tex"
	duplicate.file.source = source.file.source
	duplicateIndex, err := textCorrespondenceMany(context.Background(), []document{source, duplicate}, document{file: pdf.file, entry: docEntry{Kind: "pdf", Pages: []page{{Number: 17, Width: 600, Height: 800, Blocks: []block{{Text: text + ".", BBox: bbox{60, 80, 500, 120}}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(duplicateIndex) != 0 {
		t.Fatalf("globally ambiguous source anchor was mapped: %#v", duplicateIndex)
	}
}

func TestPublicationConfigAndNamespaceCompatibility(t *testing.T) {
	l, root, cache := coreFixture(t, map[string]string{"manual.pdf": "", "body.tex": "text"})
	withPub, err := New(Config{Sources: []Source{{ID: "a", Root: root, Publications: []Publication{{PDF: "manual.pdf", Sources: []string{"body/**/*.tex"}}}}}, CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	if withPub.namespace == l.namespace {
		t.Fatal("publication configuration did not affect semantic namespace")
	}
	for _, pub := range []Publication{{PDF: "../outside.pdf", Sources: []string{"body/**/*.tex"}}, {PDF: "manual.pdf", Sources: []string{"../outside/**/*.tex"}}, {PDF: "manual.pdf", Sources: []string{"manual.pdf"}}} {
		if _, err = New(Config{Sources: []Source{{ID: "a", Root: root, Publications: []Publication{pub}}}, CacheDir: cache}); err == nil {
			t.Fatalf("unsafe/invalid publication accepted: %#v", pub)
		}
	}
}

func TestSearchPublicationDedupAndCounterpartScopes(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	sourceText := "distinctive source paragraph carries a reliable anchor across several carefully chosen words in order and preserves enough meaningful descriptive vocabulary for conservative textual extraction correspondence"
	cfg := Config{Sources: []Source{{ID: "a", Root: root, Publications: []Publication{{PDF: "manual.pdf", Sources: []string{"body.tex"}}}}}, CacheDir: cache}
	lib, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	source := document{file: sourceFile{source: lib.config.Sources[0], doc: "body.tex"}, digest: "source-digest", entry: docEntry{Kind: "source", Text: sourceText}}
	pdf := document{file: sourceFile{source: lib.config.Sources[0], doc: "manual.pdf"}, digest: "pdf-digest", entry: docEntry{Kind: "pdf", Pages: []page{{Number: 17, Width: 600, Height: 800, Blocks: []block{{Text: sourceText, BBox: bbox{60, 80, 500, 120}}}}}}}
	includeBBox := true
	r := Request{Query: "distinctive anchor", Match: "all", IncludeBBox: &includeBBox, Limit: 5, MaxChars: 1000, SnippetChars: 1000}
	matcher, _ := newMatcher(r)
	if matcher.score(sourceText) == 0 {
		t.Fatalf("test source text does not satisfy query: %#v", matcher)
	}
	index, err := buildCorrespondenceIndex(context.Background(), []document{source, pdf}, nil)
	if err != nil {
		t.Fatal(err)
	}
	results, records, err := lib.searchDocuments(r, []document{source, pdf}, nil, index, &pageState{})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Kind != "source" || results[0].StartLine != 1 || results[0].EndLine != 1 {
		t.Fatalf("paired hit not source-first/deduplicated: %#v", results)
	}
	if len(results[0].Related) != 1 || results[0].Related[0].Page != 17 || results[0].Related[0].Method != "text_match" || results[0].Related[0].BBoxPct == nil {
		t.Fatalf("source result missing PDF physical-page relation: %#v", results[0].Related)
	}
	if len(records) != 1 || records[0].Result.Kind != "source" {
		t.Fatalf("duplicate PDF inflated frequency records: %#v", records)
	}

	pdfOnly := Request{Query: "distinctive anchor", Match: "all", Kinds: []string{"pdf"}, IncludeBBox: &includeBBox, MaxChars: 1000, SnippetChars: 1000, Limit: 5}
	pdfMatcher, _ := newMatcher(pdfOnly)
	if score := pdfMatcher.score(pdf.entry.Pages[0].Blocks[0].Text); score == 0 {
		t.Fatalf("PDF fixture does not satisfy query: %q", pdf.entry.Pages[0].Blocks[0].Text)
	}
	index, err = buildCorrespondenceIndex(context.Background(), []document{pdf}, []document{source})
	if err != nil {
		t.Fatal(err)
	}
	results, _, err = lib.searchDocuments(pdfOnly, []document{pdf}, []document{source}, index, &pageState{})
	if err != nil || len(results) != 1 || results[0].Kind != "pdf" {
		t.Fatalf("explicit PDF scope must retain PDF primary: results=%#v err=%v", results, err)
	}
	if len(results[0].Related) != 1 || results[0].Related[0].Kind != "source" || results[0].Related[0].StartLine != 1 {
		t.Fatalf("PDF result missing source line relation: %#v", results[0].Related)
	}

	sourceOnly := Request{Query: "distinctive anchor", Match: "all", Kinds: []string{"source"}, IncludeBBox: &includeBBox, MaxChars: 1000, SnippetChars: 1000, Limit: 5}
	results, _, err = lib.searchDocuments(sourceOnly, []document{source}, nil, nil, &pageState{})
	if err != nil || len(results) != 1 || results[0].Kind != "source" || len(results[0].Related) != 0 {
		t.Fatalf("source-only kind must skip PDF enrichment: results=%#v err=%v", results, err)
	}
}

func TestSearchDoesNotDropPDFOnlyQueryTerms(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	sourceText := "distinctive source paragraph carries a reliable anchor across several carefully chosen words in order and preserves enough meaningful descriptive vocabulary for conservative textual extraction correspondence"
	cfg := Config{Sources: []Source{{ID: "a", Root: root, Publications: []Publication{{PDF: "manual.pdf", Sources: []string{"body.tex"}}}}}, CacheDir: cache}
	lib, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	src := document{file: sourceFile{source: lib.config.Sources[0], doc: "body.tex"}, digest: "source", entry: docEntry{Kind: "source", Text: sourceText}}
	pdf := document{file: sourceFile{source: lib.config.Sources[0], doc: "manual.pdf"}, digest: "pdf", entry: docEntry{Kind: "pdf", Pages: []page{{Number: 1, Width: 600, Height: 800, Blocks: []block{
		{Text: sourceText, BBox: bbox{60, 80, 500, 120}},
		{Text: sourceText + " APIOnlyUniqueToken", BBox: bbox{60, 121, 500, 160}},
	}}}}}
	includeBBox := true
	r := Request{Query: "distinctive APIOnlyUniqueToken", Match: "any", Limit: 5, SnippetChars: 1000, MaxChars: 2000, IncludeBBox: &includeBBox}
	index, err := buildCorrespondenceIndex(context.Background(), []document{src, pdf}, nil)
	if err != nil {
		t.Fatal(err)
	}
	results, _, err := lib.searchDocuments(r, []document{src, pdf}, nil, index, &pageState{})
	if err != nil {
		t.Fatal(err)
	}
	var hasPDF, hasSource bool
	for _, result := range results {
		hasPDF = hasPDF || result.Kind == "pdf"
		hasSource = hasSource || result.Kind == "source"
	}
	if !hasPDF || !hasSource {
		t.Fatalf("PDF-only matching text was lost during dedup: %#v", results)
	}
}

func TestPDFLinkAggregatesAllPublicationSources(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	matchedText := "distinctive source paragraph carries a reliable anchor across several carefully chosen words in order and preserves enough meaningful descriptive vocabulary for conservative textual extraction correspondence"
	cfg := Config{Sources: []Source{{ID: "a", Root: root, Publications: []Publication{{PDF: "manual.pdf", Sources: []string{"body/**/*.tex"}}}}}, CacheDir: cache}
	lib, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	sourceConfig := lib.config.Sources[0]
	unmatched := document{file: sourceFile{source: sourceConfig, doc: "body/a-unrelated.tex"}, entry: docEntry{Kind: "source", Text: "This paragraph contains wholly unrelated wording and cannot be associated with any PDF block."}}
	matched := document{file: sourceFile{source: sourceConfig, doc: "body/z-matched.tex"}, entry: docEntry{Kind: "source", Text: matchedText}}
	pdf := document{file: sourceFile{source: sourceConfig, doc: "manual.pdf"}, entry: docEntry{Kind: "pdf", Pages: []page{{Number: 155, Width: 600, Height: 800, Blocks: []block{{Text: matchedText, BBox: bbox{60, 80, 500, 120}}}}}}}
	primary := []document{unmatched, matched, pdf}
	index, err := buildCorrespondenceIndex(context.Background(), primary, nil)
	if err != nil {
		t.Fatal(err)
	}
	pdfResult := Result{Source: "a", Doc: "manual.pdf", Kind: "pdf", Page: 155, StartLine: 1, EndLine: 1}
	locations := locationsForResult(pdfResult, []document{pdf}, []document{unmatched, matched}, index, false)
	if len(locations) != 1 || locations[0].Doc != matched.file.doc || locations[0].StartLine != 1 {
		t.Fatalf("PDF location failed to aggregate past an unmatched source: %#v", locations)
	}
	includeBBox := true
	r := Request{Query: "distinctive anchor", Match: "all", Limit: 5, MaxChars: 2000, SnippetChars: 1000, IncludeBBox: &includeBBox}
	results, _, err := lib.searchDocuments(r, primary, nil, index, &pageState{})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Kind != "source" || results[0].Doc != matched.file.doc || len(results[0].Related) != 1 || results[0].Related[0].Page != 155 {
		t.Fatalf("mixed search did not deduplicate to the matching later source: %#v", results)
	}

	firstDuplicate := matched
	firstDuplicate.file.doc = "body/a-duplicate.tex"
	partialIndex, err := completeCorrespondenceIndex(context.Background(), []document{pdf}, []document{firstDuplicate}, []string{"related publication scan stopped at limits.max_files"})
	if err != nil {
		t.Fatal(err)
	}
	partial := locationsForResult(pdfResult, []document{pdf}, []document{firstDuplicate}, partialIndex, false)
	if len(partial) != 0 {
		t.Fatalf("incomplete source scan produced a false global-unique link: %#v", partial)
	}
}

func TestCounterpartGlobFiltersFilesFromLiteralScanScope(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	files := map[string]string{"body/a.tex": "primary", "body/b.tex": "related", "body/skip.md": "not a paired source", "manual.pdf": "pdf"}
	for name, contents := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	lib, err := New(Config{Sources: []Source{{ID: "a", Root: root, Publications: []Publication{{PDF: "manual.pdf", Sources: []string{"body/**/*.tex"}}}}}, CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	primaryPath := filepath.Join(root, "body/a.tex")
	st, err := os.Stat(primaryPath)
	if err != nil {
		t.Fatal(err)
	}
	primary := sourceFile{source: lib.config.Sources[0], doc: "body/a.tex", size: st.Size()}
	counterparts, warnings, err := lib.publicationCounterparts(context.Background(), []sourceFile{primary}, Request{})
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected scoped scan warnings: %#v", warnings)
	}
	got := map[string]bool{}
	for _, f := range counterparts {
		got[f.doc] = true
	}
	if !got["body/b.tex"] || !got["manual.pdf"] || got["body/skip.md"] || got["body/a.tex"] {
		t.Fatalf("counterpart scan ignored pair globs or primary scope: %#v", got)
	}
}

func TestBareSourceGlobMatchesNestedFiles(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	files := map[string]string{"chapter.tex": "root", "nested/chapter.tex": "nested", "nested/other.tex": "other", "manual.pdf": "pdf"}
	for name, contents := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	lib, err := New(Config{Sources: []Source{{ID: "a", Root: root, Publications: []Publication{{PDF: "manual.pdf", Sources: []string{"chapter.tex"}}}}}, CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(root, "manual.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	pdf := sourceFile{source: lib.config.Sources[0], doc: "manual.pdf", size: st.Size()}
	counterparts, warnings, err := lib.publicationCounterparts(context.Background(), []sourceFile{pdf}, Request{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range counterparts {
		got[f.doc] = true
	}
	if len(warnings) != 0 || !got["chapter.tex"] || !got["nested/chapter.tex"] || got["nested/other.tex"] {
		t.Fatalf("basename source glob did not match nested paths consistently: files=%#v warnings=%#v", got, warnings)
	}
}

func TestRelatedReadKeepsPrimaryAndSourceFiltersAvoidPDF(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	cfg := Config{Sources: []Source{{ID: "a", Root: root, Publications: []Publication{{PDF: "manual.pdf", Sources: []string{"body.tex"}}}}}, CacheDir: cache, PDF: PDFSettings{PDFToText: "/missing/pdftotext"}}
	lib, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	primary := document{file: sourceFile{source: lib.config.Sources[0], doc: "body.tex"}, entry: docEntry{Kind: "source", Text: "text"}}
	r := Request{Kinds: []string{"source"}, IncludeBBox: boolPointer(false)}
	related, warnings, err := lib.loadRelatedDocuments(context.Background(), []document{primary}, r, &CacheInfo{})
	if err != nil || len(related) != 0 || len(warnings) != 0 {
		t.Fatalf("source-only request attempted PDF enrichment: related=%#v warnings=%#v", related, warnings)
	}
	if strings.Contains(strings.Join(warnings, " "), "pdftotext") {
		t.Fatalf("unexpected PDF extraction warning: %#v", warnings)
	}
}

func boolPointer(v bool) *bool { return &v }
