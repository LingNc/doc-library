package doclibrary

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

type textLink struct {
	sourceStart int
	sourceEnd   int
	pdfStart    int
	pdfEnd      int
	page        int
	box         *[4]float64
	pageWidth   float64
	pageHeight  float64
}

type correspondenceIndex map[string][]textLink

type sourceAnchor struct {
	doc  document
	para sourceParagraph
}

func publicationFor(s Source, doc string) (Publication, bool, bool) {
	for _, pub := range s.Publications {
		if doc == pub.PDF {
			return pub, true, true
		}
		for _, pattern := range pub.Sources {
			if matchesGlob(pattern, doc) {
				return pub, true, false
			}
		}
	}
	return Publication{}, false, false
}

func literalScope(pattern string) string {
	pattern = strings.ReplaceAll(pattern, "\\", "/")
	parts := strings.Split(pattern, "/")
	var literal []string
	for _, part := range parts {
		if strings.ContainsAny(part, "*?[") {
			break
		}
		literal = append(literal, part)
	}
	if len(literal) == len(parts) {
		return pattern
	}
	if len(literal) == 0 {
		return "."
	}
	return strings.Join(literal, "/")
}

func (l *Library) publicationCounterparts(ctx context.Context, primary []sourceFile, request Request) ([]sourceFile, []string, error) {
	var out []sourceFile
	var warnings []string
	primarySet := map[string]bool{}
	for _, f := range primary {
		primarySet[f.source.ID+"\x00"+f.doc] = true
	}
	seen := map[string]bool{}
	scanned := map[string][]sourceFile{}
	scanErrors := map[string]error{}
	fileCount := len(primary)
	var totalBytes int64
	for _, file := range primary {
		totalBytes += file.size
	}
scanLoop:
	for _, f := range primary {
		pub, ok, isPDF := publicationFor(f.source, f.doc)
		if !ok || !requestAllows(request, f.doc) {
			continue
		}
		patterns := append([]string(nil), pub.Sources...)
		if !isPDF {
			if !requestAllows(request, pub.PDF) {
				continue
			}
			patterns = append(patterns, pub.PDF)
		}
		for _, pattern := range patterns {
			if err := ctx.Err(); err != nil {
				return out, warnings, err
			}
			isSourceGlob := isPDF
			if !isSourceGlob {
				for _, sourcePattern := range pub.Sources {
					if pattern == sourcePattern {
						isSourceGlob = true
						break
					}
				}
			}
			scope := literalScope(pattern)
			if isSourceGlob && !strings.Contains(pattern, "/") {
				scope = "."
			}
			key := f.source.ID + "\x00" + pub.PDF + "\x00" + pattern
			files, cached := scanned[key]
			scanErr, hadErr := scanErrors[key]
			if !cached && !hadErr {
				files, scanErr = l.scan(ctx, []Source{f.source}, scope)
				if scanErr != nil {
					scanErrors[key] = scanErr
				} else {
					scanned[key] = files
				}
			}
			if scanErr != nil {
				if ctx.Err() != nil {
					return out, warnings, ctx.Err()
				}
				warnings = append(warnings, f.source.ID+":"+pattern+": related document scan unavailable: "+scanErr.Error())
				continue
			}
			for _, candidate := range files {
				if !matchesGlob(pattern, candidate.doc) {
					continue
				}
				id := candidate.source.ID + "\x00" + candidate.doc
				if primarySet[id] || seen[id] {
					continue
				}
				if l.config.Limits.MaxFiles > 0 && fileCount+1 > l.config.Limits.MaxFiles {
					warnings = append(warnings, "related publication scan stopped at limits.max_files")
					break scanLoop
				}
				if l.config.Limits.MaxTotalBytes > 0 && totalBytes+candidate.size > l.config.Limits.MaxTotalBytes {
					warnings = append(warnings, "related publication scan stopped at limits.max_total_bytes")
					break scanLoop
				}
				seen[id] = true
				out = append(out, candidate)
				fileCount++
				totalBytes += candidate.size
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].source.ID != out[j].source.ID {
			return out[i].source.ID < out[j].source.ID
		}
		return out[i].doc < out[j].doc
	})
	return out, warnings, nil
}

func correspondenceTokens(text string) []string {
	var tokens []string
	var current []rune
	flush := func() {
		if len(current) != 0 {
			tokens = append(tokens, strings.ToLower(string(current)))
			current = nil
		}
	}
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || isCJK(r) {
			current = append(current, r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

func tokenShingles(tokens []string, size int) map[string]struct{} {
	out := map[string]struct{}{}
	for i := 0; i+size <= len(tokens); i++ {
		out[strings.Join(tokens[i:i+size], "\x00")] = struct{}{}
	}
	return out
}

func correspondenceKey(source, pdf document) string {
	return source.file.source.ID + "\x00" + source.file.doc + "\x00" + pdf.file.doc
}

func textCorrespondenceMany(ctx context.Context, sources []document, pdf document) (map[string][]textLink, error) {
	result := map[string][]textLink{}
	if pdf.entry.Kind != "pdf" {
		return result, nil
	}
	var anchors []sourceAnchor
	postings := map[string][]int{}
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if source.entry.Kind != "source" || source.file.source.ID != pdf.file.source.ID {
			continue
		}
		pub, ok, isPDF := publicationFor(source.file.source, source.file.doc)
		if !ok || isPDF || pub.PDF != pdf.file.doc {
			continue
		}
		for _, para := range sourceParagraphs(source.entry.Text) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			tokens := correspondenceTokens(para.Text)
			if len(tokens) < 14 {
				continue
			}
			shingles := tokenShingles(tokens, 12)
			idx := len(anchors)
			anchors = append(anchors, sourceAnchor{doc: source, para: para})
			for gram := range shingles {
				postings[gram] = append(postings[gram], idx)
			}
		}
	}
	if len(anchors) == 0 {
		return result, nil
	}
	for _, pg := range pdf.entry.Pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for blockIndex, b := range pg.Blocks {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			pdfTokens := correspondenceTokens(b.Text)
			if len(pdfTokens) < 24 {
				continue
			}
			pdfShingles := tokenShingles(pdfTokens, 12)
			if len(pdfShingles) < 2 {
				continue
			}
			counts := map[int]int{}
			covered := map[int]map[int]struct{}{}
			for tokenIndex := 0; tokenIndex+12 <= len(pdfTokens); tokenIndex++ {
				gram := strings.Join(pdfTokens[tokenIndex:tokenIndex+12], "\x00")
				for _, anchorIndex := range postings[gram] {
					if _, duplicate := covered[anchorIndex]; !duplicate {
						covered[anchorIndex] = map[int]struct{}{}
					}
					counts[anchorIndex]++
					for position := tokenIndex; position < tokenIndex+12; position++ {
						covered[anchorIndex][position] = struct{}{}
					}
				}
			}
			match := -1
			for anchorIndex, common := range counts {
				if common < 2 || float64(len(covered[anchorIndex]))/float64(len(pdfTokens)) < .6 {
					continue
				}
				if match != -1 {
					match = -2
					break
				}
				match = anchorIndex
			}
			if match < 0 {
				continue
			}
			anchor := anchors[match]
			box := b.BBox
			key := correspondenceKey(anchor.doc, pdf)
			result[key] = append(result[key], textLink{sourceStart: anchor.para.Start, sourceEnd: anchor.para.End,
				pdfStart: blockIndex + 1, pdfEnd: blockIndex + 1, page: pg.Number, box: &box, pageWidth: pg.Width, pageHeight: pg.Height})
		}
	}
	return result, nil
}

func textCorrespondence(source document, pdf document) []textLink {
	links, _ := textCorrespondenceMany(context.Background(), []document{source}, pdf)
	return links[correspondenceKey(source, pdf)]
}

func buildCorrespondenceIndex(ctx context.Context, primary, related []document) (correspondenceIndex, error) {
	all := append(append([]document(nil), primary...), related...)
	pdfs := map[string]document{}
	for _, d := range all {
		if d.entry.Kind == "pdf" {
			pdfs[d.file.source.ID+"\x00"+d.file.doc] = d
		}
	}
	index := correspondenceIndex{}
	for _, pdf := range pdfs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		matched, err := textCorrespondenceMany(ctx, all, pdf)
		if err != nil {
			return nil, err
		}
		for key, links := range matched {
			index[key] = links
		}
	}
	return index, nil
}

func completeCorrespondenceIndex(ctx context.Context, primary, related []document, warnings []string) (correspondenceIndex, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(warnings) > 0 {
		return correspondenceIndex{}, nil
	}
	return buildCorrespondenceIndex(ctx, primary, related)
}

func relatedLocations(source document, pdf document, links []textLink, primary Result, includeBBox bool) []RelatedLocation {
	var out []RelatedLocation
	seen := map[string]int{}
	for _, link := range links {
		var loc RelatedLocation
		if primary.Kind == "source" {
			if link.sourceEnd < primary.StartLine || link.sourceStart > primary.EndLine {
				continue
			}
			loc = RelatedLocation{Source: pdf.file.source.ID, Doc: pdf.file.doc, Kind: "pdf", Page: link.page, Method: "text_match"}
			if includeBBox && link.box != nil && link.pageWidth > 0 && link.pageHeight > 0 {
				b := *link.box
				pct := [4]float64{b[0] / link.pageWidth * 100, b[1] / link.pageHeight * 100, b[2] / link.pageWidth * 100, b[3] / link.pageHeight * 100}
				loc.BBoxPct = &pct
			}
		} else if primary.Kind == "pdf" {
			if primary.Page != link.page || primary.StartLine > 0 && (link.pdfEnd < primary.StartLine || link.pdfStart > primary.EndLine) {
				continue
			}
			loc = RelatedLocation{Source: source.file.source.ID, Doc: source.file.doc, Kind: "source", StartLine: link.sourceStart, EndLine: link.sourceEnd, Method: "text_match"}
		} else {
			continue
		}
		key := fmt.Sprintf("%s\x00%s\x00%s\x00%d\x00%d\x00%d", loc.Source, loc.Doc, loc.Kind, loc.Page, loc.StartLine, loc.EndLine)
		if idx, ok := seen[key]; ok {
			if loc.BBoxPct != nil && out[idx].BBoxPct != nil {
				b, old := *loc.BBoxPct, *out[idx].BBoxPct
				old[0], old[1] = minF(old[0], b[0]), minF(old[1], b[1])
				old[2], old[3] = maxF(old[2], b[2]), maxF(old[3], b[3])
				out[idx].BBoxPct = &old
			}
			continue
		}
		seen[key] = len(out)
		out = append(out, loc)
	}
	return out
}

func locationsForResult(primary Result, primaryDocs, relatedDocs []document, index correspondenceIndex, includeBBox bool) []RelatedLocation {
	all := append(append([]document(nil), primaryDocs...), relatedDocs...)
	for _, source := range all {
		if source.file.source.ID != primary.Source || source.file.doc != primary.Doc || source.entry.Kind != "source" {
			continue
		}
		pub, ok, isPDF := publicationFor(source.file.source, source.file.doc)
		if !ok || isPDF {
			continue
		}
		for _, pdf := range all {
			if pdf.file.source.ID == source.file.source.ID && pdf.file.doc == pub.PDF && pdf.entry.Kind == "pdf" {
				return relatedLocations(source, pdf, index[correspondenceKey(source, pdf)], primary, includeBBox)
			}
		}
	}
	for _, pdf := range all {
		if pdf.file.source.ID != primary.Source || pdf.file.doc != primary.Doc || pdf.entry.Kind != "pdf" {
			continue
		}
		pub, ok, isPDF := publicationFor(pdf.file.source, pdf.file.doc)
		if !ok || !isPDF {
			continue
		}
		var out []RelatedLocation
		seen := map[string]bool{}
		for _, source := range all {
			if source.file.source.ID != pdf.file.source.ID || source.entry.Kind != "source" {
				continue
			}
			matchesPublication := false
			for _, pattern := range pub.Sources {
				if matchesGlob(pattern, source.file.doc) {
					matchesPublication = true
					break
				}
			}
			if !matchesPublication {
				continue
			}
			for _, loc := range relatedLocations(source, pdf, index[correspondenceKey(source, pdf)], primary, includeBBox) {
				key := fmt.Sprintf("%s\x00%s\x00%d\x00%d\x00%d", loc.Source, loc.Doc, loc.Page, loc.StartLine, loc.EndLine)
				if !seen[key] {
					seen[key] = true
					out = append(out, loc)
				}
			}
		}
		sort.SliceStable(out, func(i, j int) bool {
			if out[i].Doc != out[j].Doc {
				return out[i].Doc < out[j].Doc
			}
			if out[i].StartLine != out[j].StartLine {
				return out[i].StartLine < out[j].StartLine
			}
			return out[i].Page < out[j].Page
		})
		return out
	}
	return nil
}

func queryCoveragePreserved(m textMatcher, pdfText, sourceText string) bool {
	if m.score(sourceText) == 0 || m.score(pdfText) == 0 {
		return false
	}
	if m.re != nil {
		return m.re.MatchString(sourceText)
	}
	pdfNormalized := normalized(pdfText, m.sensitive)
	sourceNormalized := normalized(sourceText, m.sensitive)
	if m.mode == "phrase" {
		return strings.Contains(sourceNormalized, m.query)
	}
	for _, token := range m.tokens {
		if strings.Contains(pdfNormalized, token) && !strings.Contains(sourceNormalized, token) {
			return false
		}
	}
	return true
}

func (l *Library) loadRelatedDocuments(ctx context.Context, primary []document, r Request, info *CacheInfo) ([]document, []string, error) {
	files := make([]sourceFile, 0, len(primary))
	for _, d := range primary {
		files = append(files, d.file)
	}
	if len(r.Kinds) > 0 {
		allowsPDF := false
		for _, kind := range r.Kinds {
			if kind == "pdf" {
				allowsPDF = true
			}
		}
		if !allowsPDF {
			return nil, nil, nil
		}
	}
	if len(r.Extensions) > 0 {
		allowsPDF := false
		for _, ext := range r.Extensions {
			if strings.EqualFold(strings.TrimPrefix(ext, "."), "pdf") {
				allowsPDF = true
			}
		}
		if !allowsPDF {
			return nil, nil, nil
		}
	}
	companions, warnings, err := l.publicationCounterparts(ctx, files, r)
	if err != nil {
		return nil, warnings, err
	}
	var related []document
	for _, f := range companions {
		if err := ctx.Err(); err != nil {
			return related, warnings, err
		}
		d, err := l.loadDocument(ctx, f, info)
		if err != nil {
			if ctx.Err() != nil {
				return related, warnings, ctx.Err()
			}
			warnings = append(warnings, f.source.ID+":"+f.doc+": related document unavailable: "+err.Error())
			continue
		}
		related = append(related, d)
	}
	return related, warnings, nil
}

func (l *Library) enrichFrequentResults(ctx context.Context, results []Result, sources []Source, r Request, info *CacheInfo) ([]Result, []string, error) {
	bySource := map[string]Source{}
	for _, source := range sources {
		bySource[source.ID] = source
	}
	var primary []document
	seen := map[string]bool{}
	for _, result := range results {
		key := result.Source + "\x00" + result.Doc
		if seen[key] {
			continue
		}
		seen[key] = true
		source, ok := bySource[result.Source]
		if !ok || !allowed(source, result.Doc) || l.reservedPath(filepath.Join(source.Root, filepath.FromSlash(result.Doc))) {
			continue
		}
		file, err := l.locate([]Source{source}, result.Doc)
		if err != nil {
			continue
		}
		d, err := l.loadDocument(ctx, file, info)
		if err != nil {
			if ctx.Err() != nil {
				return results, nil, ctx.Err()
			}
			continue
		}
		primary = append(primary, d)
	}
	related, warnings, err := l.loadRelatedDocuments(ctx, primary, r, info)
	if err != nil {
		return results, warnings, err
	}
	index, err := completeCorrespondenceIndex(ctx, primary, related, warnings)
	if err != nil {
		return results, warnings, err
	}
	for i := range results {
		results[i].Related = locationsForResult(results[i], primary, related, index, *r.IncludeBBox)
	}
	return results, warnings, nil
}
