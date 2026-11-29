// Search and navigation adapt the paragraph search/reading/merge algorithms of
// compare-figure go/luadraw/docs.go and doc_files.go, MIT (c) 2026 LingNc.
package doclibrary

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

type textMatcher struct {
	query     string
	tokens    []string
	mode      string
	sensitive bool
	re        *regexp.Regexp
}

func normalized(s string, sensitive bool) string {
	rs := []rune(strings.Join(strings.Fields(s), " "))
	out := make([]rune, 0, len(rs))
	for i, r := range rs {
		if r == ' ' && i > 0 && i+1 < len(rs) && isCJK(rs[i-1]) && isCJK(rs[i+1]) {
			continue
		}
		out = append(out, r)
	}
	s = string(out)
	if !sensitive {
		s = strings.ToLower(s)
	}
	return s
}
func terms(s string) []string {
	var tokens []string
	var run []rune
	class := 0
	flush := func() {
		if len(run) > 0 {
			tokens = append(tokens, string(run))
			run = nil
		}
	}
	for _, r := range s {
		next := 0
		if isCJK(r) {
			next = 2
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			next = 1
		}
		if next == 0 {
			flush()
			class = 0
			continue
		}
		if class != next {
			flush()
		}
		class = next
		run = append(run, r)
	}
	flush()
	if len(tokens) == 0 && strings.TrimSpace(s) != "" {
		tokens = []string{s}
	}
	return tokens
}
func newMatcher(r Request) (textMatcher, error) {
	m := textMatcher{query: normalized(r.Query, r.CaseSensitive), mode: r.Match, sensitive: r.CaseSensitive}
	queryTerms := strings.Join(strings.Fields(r.Query), " ")
	if !r.CaseSensitive {
		queryTerms = strings.ToLower(queryTerms)
	}
	m.tokens = terms(queryTerms)
	if r.Regex {
		pattern := r.Query
		if !r.CaseSensitive {
			pattern = "(?i)" + pattern
		}
		re, e := regexp.Compile(pattern)
		if e != nil {
			return m, fmt.Errorf("invalid query regex: %w", e)
		}
		m.re = re
	}
	return m, nil
}
func (m textMatcher) score(text string) int {
	if m.re != nil {
		if m.re.MatchString(text) {
			return 1
		}
		return 0
	}
	text = normalized(text, m.sensitive)
	if m.mode == "phrase" {
		if strings.Contains(text, m.query) {
			return 1000
		}
		return 0
	}
	score := 0
	for _, t := range m.tokens {
		if strings.Contains(text, t) {
			score++
		} else if m.mode == "all" {
			return 0
		}
	}
	if strings.Contains(text, m.query) {
		score += 1000
	}
	return score
}
func (l *Library) normalizeRequest(r Request) (Request, error) {
	if r.OutputVersion == 0 {
		r.OutputVersion = l.config.Output.Version
	}
	if r.OutputVersion != 1 && r.OutputVersion != 2 {
		return r, fmt.Errorf("output_version must be 1 or 2")
	}
	if r.IncludeBBox == nil {
		r.IncludeBBox = l.config.Output.IncludeBBox
	}
	if r.IncludeBBox == nil {
		include := r.OutputVersion == 1
		r.IncludeBBox = &include
	}
	if r.Mode == "" {
		r.Mode = "search"
	}
	switch r.Mode {
	case "search", "read", "view", "list", "find", "grep", "frequent", "index", "status", "schema":
	default:
		return r, fmt.Errorf("unknown mode %q", r.Mode)
	}
	if r.Offset < 0 || r.Limit < 0 || r.SnippetChars < 0 || r.MaxChars < 0 || r.LineChars < 0 || r.StartLine < 0 || r.EndLine < 0 || r.Page < 0 || r.DPI < 0 || r.Zoom < 0 {
		return r, fmt.Errorf("request limits and locations cannot be negative")
	}
	if r.EndLine > 0 && r.StartLine > r.EndLine {
		return r, fmt.Errorf("end_line must not precede start_line")
	}
	if r.Limit == 0 {
		switch r.Mode {
		case "list", "find", "index", "status":
			r.Limit = minInt(100, l.config.Limits.MaxResults)
		case "frequent":
			r.Limit = minInt(8, l.config.Limits.MaxResults)
		case "grep":
			r.Limit = minInt(50, l.config.Limits.MaxResults)
		default:
			r.Limit = l.config.Search.Limit
		}
	}
	if r.Limit > l.config.Limits.MaxResults {
		return r, fmt.Errorf("limit exceeds configured max_results (%d)", l.config.Limits.MaxResults)
	}
	if r.SnippetChars == 0 {
		r.SnippetChars = l.config.Search.SnippetChars
	}
	if r.MaxChars == 0 {
		r.MaxChars = l.config.Search.MaxChars
	}
	if r.Match == "" {
		if r.Mode == "grep" {
			r.Match = "phrase"
		} else {
			r.Match = l.config.Search.Match
		}
	}
	if r.Match != "any" && r.Match != "all" && r.Match != "phrase" {
		return r, fmt.Errorf("match must be any, all, or phrase")
	}
	for _, kind := range r.Kinds {
		if kind != "source" && kind != "pdf" {
			return r, fmt.Errorf("kinds accepts source or pdf")
		}
	}
	if r.DPI > 600 || r.Zoom > 5000 {
		return r, fmt.Errorf("DPI must be <=600 and zoom <=5000")
	}
	if r.DPI > 0 && r.Zoom > 0 {
		return r, fmt.Errorf("dpi and zoom are mutually exclusive")
	}
	if r.Region != nil {
		v := r.Region
		for _, x := range []float64{v.Left, v.Top, v.Right, v.Bottom} {
			if math.IsNaN(x) || math.IsInf(x, 0) || x < 0 || x > 100 {
				return r, fmt.Errorf("region values must be finite percentages 0..100")
			}
		}
		if v.Right <= v.Left || v.Bottom <= v.Top {
			return r, fmt.Errorf("region must have positive area")
		}
	}
	if r.Mode == "search" || r.Mode == "grep" || r.Mode == "find" {
		if strings.TrimSpace(r.Query) == "" {
			return r, fmt.Errorf("%s requires query", r.Mode)
		}
	}
	return r, nil
}

func (l *Library) Execute(ctx context.Context, r Request) (Response, error) {
	resp := Response{Version: Version, OK: false, Results: []Result{}, Images: []Image{}, Cache: CacheInfo{Namespace: l.namespace}}
	var e error
	r, e = l.normalizeRequest(r)
	resp.Mode = r.Mode
	if r.OutputVersion == 2 {
		resp.Version = CompactVersion
	}
	if e != nil {
		return resp, e
	}
	if e = ctx.Err(); e != nil {
		return resp, e
	}
	if r.Mode == "schema" {
		resp.OK = true
		resp.Schema = Schema()
		return resp, nil
	}
	sources, e := l.selected(r)
	if e != nil {
		return resp, e
	}
	if len(sources) == 0 {
		return resp, fmt.Errorf("at least one configured source is required")
	}
	var records []frequencyEntry
	var paging pageState
	switch r.Mode {
	case "frequent":
		resp.Results, records, resp.Warnings, e = l.frequent(ctx, r, sources, &paging)
		if e == nil && !r.Passive {
			var relatedWarnings []string
			var relatedErr error
			resp.Results, relatedWarnings, relatedErr = l.enrichFrequentResults(ctx, resp.Results, sources, r, &resp.Cache)
			resp.Warnings = append(resp.Warnings, relatedWarnings...)
			e = relatedErr
		}
		if r.Passive {
			records = nil
		}
	case "read", "view":
		resp.Results, resp.Images, records, resp.Warnings, e = l.readOrView(ctx, r, sources, &resp.Cache, &paging)
	default:
		var files []sourceFile
		files, e = l.scan(ctx, sources, r.Doc)
		if e != nil {
			return resp, e
		}
		filtered := files[:0]
		for _, f := range files {
			if requestAllows(r, f.doc) {
				filtered = append(filtered, f)
			}
		}
		files = filtered
		switch r.Mode {
		case "list", "find", "status":
			resp.Cache.Files = len(files)
			resp.Results, e = l.navigate(r, files, &paging)
		case "grep":
			resp.Results, records, resp.Warnings, e = l.grep(ctx, r, files, &resp.Cache, &paging)
		case "search", "index":
			var docs []document
			docs, resp.Warnings, e = l.loadAll(ctx, files, &resp.Cache)
			if e != nil {
				return resp, e
			}
			var relatedDocs []document
			if r.Mode == "search" {
				var relatedWarnings []string
				var relatedErr error
				relatedDocs, relatedWarnings, relatedErr = l.loadRelatedDocuments(ctx, docs, r, &resp.Cache)
				resp.Warnings = append(resp.Warnings, relatedWarnings...)
				if relatedErr != nil {
					return resp, relatedErr
				}
				linkIndex, indexErr := completeCorrespondenceIndex(ctx, docs, relatedDocs, relatedWarnings)
				if indexErr != nil {
					return resp, indexErr
				}
				resp.Results, records, e = l.searchDocuments(r, docs, relatedDocs, linkIndex, &paging)
			} else {
				for _, d := range docs {
					resp.Results = append(resp.Results, Result{Source: d.file.source.ID, Doc: d.file.doc, Kind: d.entry.Kind, Text: d.digest})
				}
				resp.Results = paginateResults(resp.Results, r, &paging)
			}
			if e == nil && r.Mode == "search" && r.IncludeImage {
				allDocs := append(append([]document(nil), docs...), relatedDocs...)
				for _, result := range resp.Results {
					pdfSource, pdfDoc, pageNumber := result.Source, result.Doc, result.Page
					var bboxPct *[4]float64
					if result.Kind == "pdf" {
						bboxPct = result.BBoxPct
					} else {
						for _, related := range result.Related {
							if related.Kind == "pdf" {
								pdfSource, pdfDoc, pageNumber, bboxPct = related.Source, related.Doc, related.Page, related.BBoxPct
								break
							}
						}
					}
					if pageNumber < 1 {
						continue
					}
					for _, d := range allDocs {
						if d.file.source.ID != pdfSource || d.file.doc != pdfDoc || d.entry.Kind != "pdf" || pageNumber > len(d.entry.Pages) {
							continue
						}
						imageRequest := r
						if r.Region == nil && bboxPct != nil {
							b := *bboxPct
							imageRequest.Region = &Region{Left: maxF(0, b[0]-4), Top: maxF(0, b[1]-2), Right: minF(100, b[2]+4), Bottom: minF(100, b[3]+2)}
						}
						image, err := l.render(ctx, d, d.entry.Pages[pageNumber-1], imageRequest)
						if err != nil {
							return resp, err
						}
						resp.Images = append(resp.Images, image)
						break
					}
					if len(resp.Images) > 0 {
						break
					}
				}
			}
		}
	}
	if e != nil {
		return resp, e
	}
	if len(records) > 0 {
		warnings, err := l.recordFrequency(ctx, records)
		if err != nil {
			return resp, fmt.Errorf("frequency cache update failed: %w", err)
		}
		resp.Warnings = append(resp.Warnings, warnings...)
	}
	if resp.Results == nil {
		resp.Results = []Result{}
	}
	if resp.Images == nil {
		resp.Images = []Image{}
	}
	for _, result := range resp.Results {
		if result.Truncated {
			resp.Truncated = true
		}
	}
	if resp.Truncated {
		resp.Warnings = append(resp.Warnings, "result snippet truncated; increase snippet_chars, line_chars, or max_chars to read more")
	}
	if paging.budgetStopped {
		resp.Truncated = true
		resp.Warnings = append(resp.Warnings, "result text budget reached; increase max_chars or narrow the request")
	}
	resp.NextOffset = paging.next
	if paging.next != nil {
		resp.Warnings = append(resp.Warnings, fmt.Sprintf("more results available at offset=%d", *paging.next))
	}
	projectResults(resp.Results, r.OutputVersion, *r.IncludeBBox)
	resp.Text = formatResults(resp.Results)
	if r.OutputVersion == 2 {
		resp.Warnings = compactWarnings(resp.Warnings)
		resp.Text = formatCompactResults(resp.Results)
	}
	resp.OK = true
	return resp, nil
}
func requestAllows(r Request, doc string) bool {
	kind := "source"
	if strings.EqualFold(filepath.Ext(doc), ".pdf") {
		kind = "pdf"
	}
	if len(r.Kinds) > 0 {
		ok := false
		for _, k := range r.Kinds {
			if k == kind {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	if len(r.Extensions) > 0 {
		ext := strings.ToLower(filepath.Ext(doc))
		ok := false
		for _, x := range r.Extensions {
			if !strings.HasPrefix(x, ".") {
				x = "." + x
			}
			if strings.EqualFold(x, ext) {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// pageState keeps result-set continuation separate from snippet truncation.
type pageState struct {
	next          *int
	budgetStopped bool
}

type pageCollector struct {
	r       Request
	state   *pageState
	seen    int
	used    int
	results []Result
	records []frequencyEntry
}

func (p *pageCollector) add(c candidate) bool {
	index := p.seen
	p.seen++
	if index < p.r.Offset {
		return true
	}
	if len(p.results) >= p.r.Limit || p.used >= p.r.MaxChars {
		next := p.r.Offset + len(p.results)
		p.state.next = &next
		p.state.budgetStopped = p.used >= p.r.MaxChars
		return false
	}
	remaining := p.r.MaxChars - p.used
	if len([]rune(c.result.Text)) > remaining {
		c.result.Text = truncate(c.result.Text, remaining)
		c.result.Truncated = true
	}
	p.used += len([]rune(c.result.Text))
	p.results = append(p.results, c.result)
	p.records = append(p.records, c.records...)
	return true
}

func paginateCandidates(candidates []candidate, r Request, state *pageState) ([]Result, []frequencyEntry) {
	p := pageCollector{r: r, state: state}
	for _, c := range candidates {
		if !p.add(c) {
			break
		}
	}
	return p.results, p.records
}

func paginateResults(results []Result, r Request, state *pageState) []Result {
	p := pageCollector{r: r, state: state}
	for _, result := range results {
		if !p.add(candidate{result: result}) {
			break
		}
	}
	return p.results
}
func formatResults(results []Result) string {
	var rows []string
	for _, r := range results {
		where := r.Source + ":" + r.Doc
		if r.Page > 0 {
			where += fmt.Sprintf("#page=%d blocks %d-%d", r.Page, r.StartLine, r.EndLine)
		} else if r.StartLine > 0 {
			where += fmt.Sprintf(":%d-%d", r.StartLine, r.EndLine)
		}
		if r.Text != "" {
			where += "\n" + r.Text
		}
		where += formatRelatedLocations(r.Related)
		rows = append(rows, where)
	}
	return strings.Join(rows, "\n\n")
}
func resultFor(d document, h hit) Result {
	result := Result{Source: d.file.source.ID, Doc: h.doc, Kind: h.kind, Page: h.page, StartLine: h.line, EndLine: h.end, Text: h.text, Score: float64(h.score) * d.file.source.Weight, EntryID: entryID(d.file.source.ID, h.doc, h.page, h.line, h.end)}
	if h.box != nil {
		b := *h.box
		result.BBox = &b
		result.PageWidth = h.info.Width
		result.PageHeight = h.info.Height
		pct := [4]float64{b[0] / h.info.Width * 100, b[1] / h.info.Height * 100, b[2] / h.info.Width * 100, b[3] / h.info.Height * 100}
		result.BBoxPct = &pct
	}
	return result
}

type candidate struct {
	result  Result
	records []frequencyEntry
}

func (l *Library) searchDocuments(r Request, docs []document, relatedDocs []document, linkIndex correspondenceIndex, paging *pageState) ([]Result, []frequencyEntry, error) {
	matcher, e := newMatcher(r)
	if e != nil {
		return nil, nil, e
	}
	var candidates []candidate
	for _, d := range docs {
		var hits []hit
		if d.entry.Kind == "source" {
			for _, p := range sourceParagraphs(d.entry.Text) {
				score := matcher.score(p.Text)
				if score > 0 {
					hits = append(hits, hit{score: score, doc: d.file.doc, kind: "source", line: p.Start, end: p.End, text: p.Text, segments: []hitSegment{{doc: d.file.doc, start: p.Start, end: p.End, text: p.Text, kind: "source"}}})
				}
			}
		} else {
			for _, pg := range d.entry.Pages {
				for i, b := range pg.Blocks {
					score := matcher.score(b.Text)
					if score > 0 {
						box := b.BBox
						hits = append(hits, hit{score: score, doc: d.file.doc, kind: "pdf", page: pg.Number, line: i + 1, end: i + 1, text: b.Text, box: &box, info: pg, segments: []hitSegment{{doc: d.file.doc, page: pg.Number, start: i + 1, end: i + 1, text: b.Text, kind: "pdf"}}})
					}
				}
			}
		}
		hits = dedupHits(mergePDFHits(hits))
		for _, h := range hits {
			c := candidate{result: resultFor(d, h)}
			for _, seg := range h.segments {
				result := Result{Source: d.file.source.ID, Doc: seg.doc, Kind: seg.kind, Page: seg.page, StartLine: seg.start, EndLine: seg.end, Text: seg.text}
				c.records = append(c.records, frequencyEntry{Result: result, Digest: d.digest})
			}
			if len(c.records) > 0 {
				p := c.records[0].Result
				c.result.EntryID = entryID(p.Source, p.Doc, p.Page, p.StartLine, p.EndLine)
			}
			candidates = append(candidates, c)
		}
	}
	suppressed := make([]bool, len(candidates))
	scoreUpdates := map[int]float64{}
	for i := range candidates {
		c := &candidates[i]
		c.result.Related = locationsForResult(c.result, docs, relatedDocs, linkIndex, *r.IncludeBBox || r.IncludeImage)
		if c.result.Kind != "pdf" || len(c.records) == 0 {
			continue
		}
		allCanonical := true
		matchedSources := map[int]bool{}
		for _, record := range c.records {
			locs := locationsForResult(record.Result, docs, relatedDocs, linkIndex, false)
			matched := false
			for _, loc := range locs {
				if loc.Kind != "source" {
					continue
				}
				for sourceIndex, sourceCandidate := range candidates {
					if sourceCandidate.result.Kind == "source" && sourceCandidate.result.Source == loc.Source && sourceCandidate.result.Doc == loc.Doc && sourceCandidate.result.EndLine >= loc.StartLine && sourceCandidate.result.StartLine <= loc.EndLine && queryCoveragePreserved(matcher, record.Result.Text, sourceCandidate.result.Text) {
						matched = true
						matchedSources[sourceIndex] = true
						break
					}
				}
				if matched {
					break
				}
			}
			if !matched {
				allCanonical = false
				break
			}
		}
		if allCanonical {
			suppressed[i] = true
			for sourceIndex := range matchedSources {
				if c.result.Score > scoreUpdates[sourceIndex] {
					scoreUpdates[sourceIndex] = c.result.Score
				}
			}
		}
	}
	var linked []candidate
	for i := range candidates {
		if suppressed[i] {
			continue
		}
		if score := scoreUpdates[i]; score > candidates[i].result.Score {
			candidates[i].result.Score = score
		}
		linked = append(linked, candidates[i])
	}
	candidates = linked
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i].result, candidates[j].result
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		if a.Doc != b.Doc {
			return a.Doc < b.Doc
		}
		if a.Page != b.Page {
			return a.Page < b.Page
		}
		return a.StartLine < b.StartLine
	})
	for i := range candidates {
		result := &candidates[i].result
		original := result.Text
		result.Text = truncate(searchSnippet(original, r.SnippetChars), r.SnippetChars)
		result.Truncated = len([]rune(result.Text)) < len([]rune(strings.TrimSpace(strings.Join(strings.Fields(original), " "))))
	}
	results, records := paginateCandidates(candidates, r, paging)
	return results, records, nil
}

func (l *Library) navigate(r Request, files []sourceFile, paging *pageState) ([]Result, error) {
	var results []Result
	scope, e := cleanDoc(r.Doc)
	if e != nil {
		return nil, e
	}
	seen := map[string]bool{}
	var pattern *regexp.Regexp
	if r.Mode == "find" && strings.ContainsAny(r.Query, "*?[") {
		query := r.Query
		if !r.CaseSensitive {
			query = strings.ToLower(query)
		}
		pattern, e = compileGlob(query)
		if e != nil {
			return nil, e
		}
	}
	for _, f := range files {
		doc := f.doc
		kind := "file"
		if r.Mode == "find" {
			lowDoc, lowQuery := doc, r.Query
			if !r.CaseSensitive {
				lowDoc = strings.ToLower(doc)
				lowQuery = strings.ToLower(r.Query)
			}
			if pattern != nil {
				if !pattern.MatchString(lowDoc) {
					continue
				}
			} else if !strings.Contains(lowDoc, lowQuery) {
				continue
			}
		}
		if r.Mode == "list" && !r.Recursive {
			relative := doc
			if scope != "." {
				relative = strings.TrimPrefix(doc, scope+"/")
			}
			if at := strings.IndexByte(relative, '/'); at >= 0 {
				kind = "directory"
				relative = relative[:at+1]
			}
			if scope != "." {
				doc = scope + "/" + relative
			} else {
				doc = relative
			}
		}
		key := f.source.ID + "\x00" + doc
		if seen[key] {
			continue
		}
		seen[key] = true
		result := Result{Source: f.source.ID, Doc: doc, Kind: kind}
		if r.Mode == "status" {
			result.Text = fmt.Sprintf("bytes=%d (not extracted)", f.size)
		}
		results = append(results, result)
	}
	return paginateResults(results, r, paging), nil
}
func (l *Library) grep(ctx context.Context, r Request, files []sourceFile, info *CacheInfo, paging *pageState) ([]Result, []frequencyEntry, []string, error) {
	matcher, e := newMatcher(r)
	if e != nil {
		return nil, nil, nil, e
	}
	p := pageCollector{r: r, state: paging}
	var warnings []string
	for _, f := range files {
		if knownBinary(f.doc) || strings.EqualFold(filepath.Ext(f.doc), ".pdf") {
			continue
		}
		if e = ctx.Err(); e != nil {
			return nil, nil, nil, e
		}
		d, err := l.loadDocument(ctx, f, info)
		if err != nil {
			if strings.Contains(err.Error(), "binary or invalid UTF-8") {
				warnings = append(warnings, f.source.ID+":"+f.doc+": skipped binary file")
				continue
			}
			return nil, nil, nil, err
		}
		for n, line := range strings.Split(d.entry.Text, "\n") {
			if matcher.score(line) == 0 {
				continue
			}
			text := truncate(line, r.SnippetChars)
			result := Result{Source: f.source.ID, Doc: f.doc, Kind: "source", StartLine: n + 1, EndLine: n + 1, Text: text, EntryID: entryID(f.source.ID, f.doc, 0, n+1, n+1), Truncated: len([]rune(text)) < len([]rune(line))}
			if !p.add(candidate{result: result, records: []frequencyEntry{{Result: result, Digest: d.digest}}}) {
				return p.results, p.records, warnings, nil
			}
		}
	}
	return p.results, p.records, warnings, nil
}
func splitPageRef(name string) (string, int, error) {
	at := strings.LastIndex(name, "#page=")
	if at < 0 {
		return name, 0, nil
	}
	n, e := strconv.Atoi(name[at+6:])
	if e != nil || n < 1 {
		return "", 0, fmt.Errorf("invalid #page selector")
	}
	return name[:at], n, nil
}
func (l *Library) locate(sources []Source, name string) (sourceFile, error) {
	doc, e := cleanDoc(name)
	if e != nil {
		return sourceFile{}, e
	}
	if doc == "." {
		return sourceFile{}, fmt.Errorf("read/view requires a document path")
	}
	var found []sourceFile
	for _, s := range sources {
		if !allowed(s, doc) {
			continue
		}
		root, e := os.OpenRoot(s.Root)
		if e != nil {
			return sourceFile{}, e
		}
		st, err := root.Stat(filepath.FromSlash(doc))
		root.Close()
		if err == nil && st.Mode().IsRegular() {
			found = append(found, sourceFile{s, doc, st.Size()})
		}
	}
	if len(found) > 1 {
		return sourceFile{}, fmt.Errorf("document %s occurs in multiple sources; select source explicitly", doc)
	}
	if len(found) == 1 {
		return found[0], nil
	}
	return sourceFile{}, fmt.Errorf("document not found or excluded by configured source policy: %s", doc)
}
func (l *Library) readOrView(ctx context.Context, r Request, sources []Source, info *CacheInfo, paging *pageState) ([]Result, []Image, []frequencyEntry, []string, error) {
	name := r.Doc
	if name == "" {
		name = r.Query
	}
	name, ref, e := splitPageRef(name)
	if e != nil {
		return nil, nil, nil, nil, e
	}
	if ref > 0 {
		if r.Page > 0 && r.Page != ref {
			return nil, nil, nil, nil, fmt.Errorf("page argument conflicts with #page selector")
		}
		r.Page = ref
	}
	if !requestAllows(r, name) {
		return nil, nil, nil, nil, fmt.Errorf("document excluded by request kinds/extensions filter")
	}
	file, e := l.locate(sources, name)
	if e != nil {
		return nil, nil, nil, nil, e
	}
	d, e := l.loadDocument(ctx, file, info)
	if e != nil {
		return nil, nil, nil, nil, e
	}
	info.Fingerprint = d.key
	var records []frequencyEntry
	var warnings []string
	var results []Result
	var images []Image
	start := r.StartLine
	if start == 0 {
		start = 1
	}
	end := r.EndLine
	if end == 0 {
		end = start + l.config.Limits.ReadLines - 1
	}
	if end-start+1 > l.config.Limits.ReadLines {
		end = start + l.config.Limits.ReadLines - 1
		warnings = append(warnings, "read range capped by limits.read_lines")
	}
	if d.entry.Kind == "source" {
		if r.Mode == "view" {
			return nil, nil, nil, nil, fmt.Errorf("view requires a PDF document")
		}
		if r.Page > 0 {
			return nil, nil, nil, nil, fmt.Errorf("page applies only to PDF documents")
		}
		lines := strings.Split(d.entry.Text, "\n")
		end = minInt(end, len(lines))
		if start <= end {
			original := strings.Join(lines[start-1:end], "\n")
			visible := truncate(original, r.MaxChars)
			actualEnd := start + strings.Count(visible, "\n")
			if len([]rune(visible)) < len([]rune(original)) {
				end = actualEnd
			}
			result := Result{Source: file.source.ID, Doc: file.doc, Kind: "source", StartLine: start, EndLine: end, Text: visible, Truncated: len([]rune(visible)) < len([]rune(original))}
			results = append(results, result)
			for _, p := range sourceParagraphs(d.entry.Text) {
				if p.End >= start && p.Start <= end {
					records = append(records, frequencyEntry{Result: Result{Source: file.source.ID, Doc: file.doc, Kind: "source", StartLine: p.Start, EndLine: p.End, Text: p.Text}, Digest: d.digest})
				}
			}
		}
	} else {
		n := r.Page
		if n == 0 {
			n = 1
		}
		if n > len(d.entry.Pages) {
			return nil, nil, nil, nil, fmt.Errorf("page %d out of range; PDF has %d pages", n, len(d.entry.Pages))
		}
		pg := d.entry.Pages[n-1]
		if len(pg.Blocks) == 0 {
			warnings = append(warnings, "PDF page has no extractable text; no OCR is performed")
		}
		if r.Mode == "view" {
			image, e := l.render(ctx, d, pg, r)
			if e != nil {
				return nil, nil, nil, nil, e
			}
			images = append(images, image)
			region := regionFor(r)
			bb := [4]float64{region.Left * pg.Width / 100, region.Top * pg.Height / 100, region.Right * pg.Width / 100, region.Bottom * pg.Height / 100}
			pct := [4]float64{region.Left, region.Top, region.Right, region.Bottom}
			results = append(results, Result{Source: file.source.ID, Doc: file.doc, Kind: "pdf", Page: n, BBox: &bb, BBoxPct: &pct, PageWidth: pg.Width, PageHeight: pg.Height})
			for i, b := range pg.Blocks {
				if b.BBox[2] >= bb[0] && b.BBox[0] <= bb[2] && b.BBox[3] >= bb[1] && b.BBox[1] <= bb[3] {
					records = append(records, frequencyEntry{Result: Result{Source: file.source.ID, Doc: file.doc, Kind: "pdf", Page: n, StartLine: i + 1, EndLine: i + 1, Text: b.Text}, Digest: d.digest})
				}
			}
		} else {
			end = minInt(end, len(pg.Blocks))
			used := 0
			for i := start; i <= end; i++ {
				if used >= r.MaxChars {
					paging.budgetStopped = true
					break
				}
				b := pg.Blocks[i-1]
				h := hit{doc: file.doc, kind: "pdf", page: n, line: i, end: i, text: b.Text, box: &b.BBox, info: pg}
				result := resultFor(d, h)
				result.Text = truncate(result.Text, r.MaxChars-used)
				result.Truncated = len([]rune(result.Text)) < len([]rune(b.Text))
				used += len([]rune(result.Text))
				results = append(results, result)
				record := result
				record.Text = b.Text
				records = append(records, frequencyEntry{Result: record, Digest: d.digest})
			}
		}
	}
	if e == nil && len(results) > 0 {
		relatedDocs, relatedWarnings, relatedErr := l.loadRelatedDocuments(ctx, []document{d}, r, info)
		if relatedErr != nil {
			return nil, nil, nil, warnings, relatedErr
		}
		warnings = append(warnings, relatedWarnings...)
		linkIndex, indexErr := completeCorrespondenceIndex(ctx, []document{d}, relatedDocs, relatedWarnings)
		if indexErr != nil {
			return nil, nil, nil, warnings, indexErr
		}
		for i := range results {
			results[i].Related = locationsForResult(results[i], []document{d}, relatedDocs, linkIndex, *r.IncludeBBox)
		}
	}
	return results, images, records, warnings, nil
}
