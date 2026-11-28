package doclibrary

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func noteFixture(t *testing.T) (*Library, string, string) {
	t.Helper()
	root, cache := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "official.md"), []byte("# Official\n\nOfficial resource\n"), 0600); err != nil {
		t.Fatal(err)
	}
	l, err := New(Config{Sources: []Source{{ID: "shared", Root: root, NotesDir: "notes"}}, CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	return l, root, cache
}

func doNote(t *testing.T, l *Library, r NoteRequest) NoteResponse {
	t.Helper()
	resp, err := l.Note(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Version != NotesVersion || resp.Action != r.Action || resp.Notes == nil {
		t.Fatalf("invalid note response: %#v", resp)
	}
	return resp
}

func TestNotesCRUDSharedAuthorsRecoveryAndDedup(t *testing.T) {
	l, root, _ := noteFixture(t)
	if _, err := os.Stat(filepath.Join(root, "notes")); !os.IsNotExist(err) {
		t.Fatalf("New created notes directory: %v", err)
	}
	if got := doNote(t, l, NoteRequest{Action: "list"}); len(got.Notes) != 0 {
		t.Fatal(got)
	}
	created := doNote(t, l, NoteRequest{Action: "create", Title: "Shared 方法", Content: "oldparagraph\n"})
	n := created.Notes[0]
	if n.Content != "# Shared 方法\n\noldparagraph\n" || n.Revision != hashBytes([]byte(n.Content)) || !strings.HasPrefix(n.Doc, "notes/note-") || len(filepath.Base(n.Doc)) != 32 {
		t.Fatalf("unexpected canonical note: %#v", n)
	}
	if got := doNote(t, l, NoteRequest{Action: "create", Title: "Shared 方法", Content: n.Content}); !got.Deduplicated || got.Notes[0] != n {
		t.Fatalf("canonical duplicate did not return same note: %#v", got)
	}
	if got := doNote(t, l, NoteRequest{Action: "create", Title: "Shared 方法", Content: "differentbody"}); got.Deduplicated || got.Notes[0].Doc == n.Doc {
		t.Fatal("same title with different body deduplicated")
	}
	// A second author/library/cache may read and edit the same shared note.
	other, err := New(Config{Sources: []Source{{ID: "shared", Root: root, NotesDir: "notes"}}, CacheDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if got := doNote(t, other, NoteRequest{Action: "read", Doc: n.Doc}); got.Notes[0] != n {
		t.Fatal(got)
	}
	updated := doNote(t, other, NoteRequest{Action: "update", Doc: n.Doc, Revision: n.Revision, Content: "# Revised\n\nnewparagraph\n"}).Notes[0]
	if updated.Title != "Revised" || updated.Revision == n.Revision {
		t.Fatal(updated)
	}
	for _, action := range []string{"update", "delete"} {
		_, err := l.Note(context.Background(), NoteRequest{Action: action, Doc: n.Doc, Revision: n.Revision, Content: map[string]string{"update": "stale overwrite"}[action]})
		if !errors.Is(err, ErrNoteConflict) {
			t.Fatalf("stale %s not rejected: %v", action, err)
		}
	}
	deleted := doNote(t, l, NoteRequest{Action: "delete", Doc: n.Doc, Revision: updated.Revision}).Notes[0]
	if !deleted.Deleted || deleted.Content != updated.Content || deleted.Revision != updated.Revision {
		t.Fatal(deleted)
	}
	if got := doNote(t, other, NoteRequest{Action: "read", Doc: n.Doc}); got.Notes[0] != deleted {
		t.Fatalf("deleted read lost recovery handle: %#v", got)
	}
	for _, got := range doNote(t, other, NoteRequest{Action: "list"}).Notes {
		if got.Doc == n.Doc || got.Deleted || got.Content != "" {
			t.Fatal(got)
		}
	}
	if _, err := l.Note(context.Background(), NoteRequest{Action: "restore", Doc: n.Doc, Revision: n.Revision}); !errors.Is(err, ErrNoteConflict) {
		t.Fatalf("stale restore accepted: %v", err)
	}
	restored := doNote(t, other, NoteRequest{Action: "restore", Doc: n.Doc, Revision: deleted.Revision}).Notes[0]
	if restored != updated {
		t.Fatalf("restore changed content/revision: %#v", restored)
	}
	if _, err := l.Note(context.Background(), NoteRequest{Action: "restore", Doc: n.Doc, Revision: deleted.Revision}); !errors.Is(err, ErrNoteConflict) {
		t.Fatalf("restore overwrote live note: %v", err)
	}
	// Saved revisions remain immutable through repeated update/delete/restore.
	var archives []string
	err = filepath.WalkDir(filepath.Join(root, "notes", ".history", "revisions"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			archives = append(archives, p)
		}
		return err
	})
	if err != nil || len(archives) != 2 {
		t.Fatalf("history: %v %v", archives, err)
	}
	for _, p := range archives {
		b, err := os.ReadFile(p)
		if err != nil || strings.TrimSuffix(filepath.Base(p), ".md") != hashBytes(b) {
			t.Fatalf("archive revision changed: %s %v", p, err)
		}
	}
}

func TestNotesImmediateQueriesFrequencyAndArchiveIsolation(t *testing.T) {
	l, root, cache := noteFixture(t)
	n := doNote(t, l, NoteRequest{Action: "create", Title: "Cache", Content: "oldparagraph\n"}).Notes[0]
	if got := coreExecute(t, l, Request{Mode: "frequent", Passive: true}); len(got.Results) != 0 {
		t.Fatal("save increased frequency")
	}
	assertVisible := func(l *Library, needle string, want bool) {
		t.Helper()
		for _, mode := range []string{"search", "list", "find", "grep"} {
			r := Request{Mode: mode, Source: "shared", Doc: "notes", Query: needle, Recursive: true, Match: "phrase"}
			if mode == "find" {
				r.Query = "*.md"
			}
			got := coreExecute(t, l, r)
			found := false
			for _, hit := range got.Results {
				if strings.Contains(hit.Doc, ".history") || strings.Contains(hit.Doc, ".lock") {
					t.Fatalf("%s leaked reserved path: %#v", mode, hit)
				}
				found = found || hit.Doc == n.Doc
			}
			if found != want {
				t.Fatalf("%s visibility=%v want %v: %#v", mode, found, want, got)
			}
		}
		read, err := l.Execute(context.Background(), Request{Mode: "read", Doc: n.Doc})
		if want && (err != nil || !strings.Contains(read.Text, needle)) || !want && err == nil {
			t.Fatalf("read visibility want %v: %#v %v", want, read, err)
		}
	}
	assertVisible(l, "oldparagraph", true)
	freq := coreExecute(t, l, Request{Mode: "frequent", Passive: true})
	if len(freq.Results) == 0 {
		t.Fatal("query did not record frequency")
	}
	oldID := freq.Results[0].EntryID
	n = doNote(t, l, NoteRequest{Action: "update", Doc: n.Doc, Revision: n.Revision, Content: "# Cache\n\nnewparagraph\n"}).Notes[0]
	if got := coreExecute(t, l, Request{Mode: "frequent", Passive: true}); len(got.Results) != 0 {
		t.Fatalf("stale paragraph reappeared after update: %#v", got)
	}
	if _, err := l.Execute(context.Background(), Request{Mode: "frequent", EntryID: oldID, Passive: true}); err == nil {
		t.Fatal("stale frequency entry filled after update")
	}
	if got := coreExecute(t, l, Request{Query: "oldparagraph", Match: "phrase"}); len(got.Results) != 0 {
		t.Fatalf("history matched query: %#v", got)
	}
	assertVisible(l, "newparagraph", true)
	newID := coreExecute(t, l, Request{Mode: "frequent", Passive: true}).Results[0].EntryID
	deleted := doNote(t, l, NoteRequest{Action: "delete", Doc: n.Doc, Revision: n.Revision}).Notes[0]
	assertVisible(l, "newparagraph", false)
	if got := coreExecute(t, l, Request{Mode: "frequent", Passive: true}); len(got.Results) != 0 {
		t.Fatal("deleted note remained frequent")
	}
	if _, err := l.Execute(context.Background(), Request{Mode: "frequent", EntryID: newID, Passive: true}); err == nil {
		t.Fatal("deleted note filled from frequency")
	}
	// Even permissive allowlists and forged historical frequency entries cannot
	// expose archives, deleted metadata, staging files or their symlink aliases.
	var reserved []string
	err := filepath.WalkDir(filepath.Join(root, "notes", ".history"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			reserved = append(reserved, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil || len(reserved) == 0 {
		t.Fatal(err)
	}
	// A leftover staging file is never indexed, even with an unrestricted source.
	staging := "notes/.doc-library-note-tmp-leftover.md"
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(staging)), []byte("draftsecret"), 0600); err != nil {
		t.Fatal(err)
	}
	reserved = append(reserved, staging)
	for _, doc := range reserved {
		if _, err := l.Execute(context.Background(), Request{Mode: "read", Doc: doc}); err == nil {
			t.Fatalf("read exposed archive %s", doc)
		}
		b, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(doc)))
		_, err := l.recordFrequency(context.Background(), []frequencyEntry{{Result: Result{Source: "shared", Doc: doc, Text: string(b), StartLine: 1, EndLine: 1}, Digest: hashBytes(b)}})
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := coreExecute(t, l, Request{Query: "draftsecret", Match: "phrase"}); len(got.Results) != 0 {
		t.Fatal("leftover staging content entered query index")
	}
	if got := coreExecute(t, l, Request{Mode: "frequent", Passive: true}); len(got.Results) != 0 {
		t.Fatalf("reserved frequency leaked: %#v", got)
	}
	alias := filepath.Join(root, "alias.md")
	if err := os.Symlink(filepath.Join(root, filepath.FromSlash(reserved[0])), alias); err == nil {
		if _, err := l.Execute(context.Background(), Request{Mode: "read", Doc: "alias.md"}); err == nil {
			t.Fatal("query symlink alias exposed archive")
		}
	}
	other, err := New(Config{Sources: []Source{{ID: "shared", Root: root, NotesDir: "notes"}}, CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	assertVisible(other, "newparagraph", false)
	doNote(t, other, NoteRequest{Action: "restore", Doc: deleted.Doc, Revision: deleted.Revision})
	assertVisible(l, "newparagraph", true)
	assertVisible(other, "newparagraph", true)
}

func TestNotesConfigurationAndReadOnlyBoundaries(t *testing.T) {
	l, root, cache := noteFixture(t)
	for _, dir := range []string{".", "..", "../notes", "/tmp/notes", "C:/notes", "notes/../other", "notes/./sub", "notes\\sub", "notes/", ".history", "notes/.lock", ".doc-library-preview-example"} {
		if _, err := New(Config{Sources: []Source{{ID: "s", Root: root, NotesDir: dir}}, CacheDir: cache}); err == nil {
			t.Errorf("unsafe notes_dir accepted: %q", dir)
		}
	}
	for _, source := range []Source{
		{ID: "s", Root: root, NotesDir: "notes", Extensions: []string{".txt"}},
		{ID: "s", Root: root, NotesDir: "notes", Include: []string{"official/**"}},
		{ID: "s", Root: root, NotesDir: "notes", Exclude: []string{"notes/**"}},
	} {
		if _, err := New(Config{Sources: []Source{source}, CacheDir: cache}); err == nil {
			t.Fatalf("non-indexable notes accepted: %#v", source)
		}
	}
	valid, err := New(Config{Sources: []Source{{ID: "s", Root: root, NotesDir: "notes", Include: []string{"notes/**/*.md"}, Extensions: []string{"md"}}}, CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	doNote(t, valid, NoteRequest{Action: "create", Title: "Included", Content: "body"})
	n := doNote(t, l, NoteRequest{Action: "create", Title: "Safe", Content: "body"}).Notes[0]
	for _, doc := range []string{"official.md", "notes", "notes/../official.md", "notes/.history/private.md", "notes/.lock", "../escape.md", "/etc/passwd", filepath.Join(root, filepath.FromSlash(n.Doc))} {
		for _, action := range []string{"read", "update", "delete", "restore"} {
			_, err := l.Note(context.Background(), NoteRequest{Action: action, Doc: doc, Revision: n.Revision, Content: map[string]string{"update": "overwrite"}[action]})
			if err == nil {
				t.Errorf("unsafe %s accepted: %q", action, doc)
			}
		}
	}
	ro, err := New(Config{Sources: []Source{{ID: "shared", Root: root}}, CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"create", "list", "read", "update", "delete", "restore"} {
		r := NoteRequest{Action: action, Source: "shared", Title: "Title", Content: "body"}
		if action != "create" {
			r.Title, r.Content = "", ""
			r.Doc, r.Revision = n.Doc, n.Revision
			if action == "list" {
				r.Doc, r.Revision = "", ""
			}
			if action == "update" {
				r.Content = "body"
			}
		}
		if _, err := ro.Note(context.Background(), r); err == nil {
			t.Fatalf("read-only notes accepted %s", action)
		}
	}
	multi, err := New(Config{Sources: []Source{{ID: "shared", Root: root, NotesDir: "notes"}, {ID: "second", Root: root, NotesDir: "other"}}, CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := multi.Note(context.Background(), NoteRequest{Action: "list"}); err == nil {
		t.Fatal("ambiguous writable source accepted")
	}
	doNote(t, multi, NoteRequest{Action: "list", Source: "shared"})
	b, _ := os.ReadFile(filepath.Join(root, "official.md"))
	if string(b) != "# Official\n\nOfficial resource\n" {
		t.Fatal("official document changed")
	}
}

func TestNotesSymlinkHardlinkAndDirectoryBoundaries(t *testing.T) {
	l, root, cache := noteFixture(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, dir := range []string{"linked", "linked/child"} {
		if _, err := New(Config{Sources: []Source{{ID: "s", Root: root, NotesDir: dir}}, CacheDir: cache}); err == nil {
			t.Fatalf("symlink notes directory accepted: %s", dir)
		}
	}
	n := doNote(t, l, NoteRequest{Action: "create", Title: "Safe", Content: "body"}).Notes[0]
	if err := os.Symlink(filepath.Join(root, "official.md"), filepath.Join(root, "notes", "alias.md")); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"read", "update", "delete"} {
		_, err := l.Note(context.Background(), NoteRequest{Action: action, Doc: "notes/alias.md", Revision: n.Revision, Content: map[string]string{"update": "overwrite"}[action]})
		if err == nil {
			t.Fatalf("symlink file accepted by %s", action)
		}
	}
	original := filepath.Join(outside, "original.md")
	if err := os.WriteFile(original, []byte("# External\n\nbody"), 0600); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(root, "notes", "hard.md")
	if err := os.Link(original, linked); err != nil {
		t.Skipf("hardlinks unavailable: %v", err)
	}
	hard := doNote(t, l, NoteRequest{Action: "read", Doc: "notes/hard.md"}).Notes[0]
	doNote(t, l, NoteRequest{Action: "update", Doc: hard.Doc, Revision: hard.Revision, Content: "# Replaced\n\nnewbody"})
	if b, err := os.ReadFile(original); err != nil || string(b) != "# External\n\nbody" {
		t.Fatalf("update mutated hardlinked original: %s %v", b, err)
	}
	// Replacing a configured directory after New must also fail safely.
	fresh, err := New(Config{Sources: []Source{{ID: "s", Root: root, NotesDir: "future"}}, CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "future")); err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.Note(context.Background(), NoteRequest{Action: "create", Title: "Escape", Content: "body"}); err == nil {
		t.Fatal("post-New notes directory replacement escaped")
	}
}

func TestNotesPaginationValidationAndCancellation(t *testing.T) {
	l, root, _ := noteFixture(t)
	for i := 0; i < 3; i++ {
		doNote(t, l, NoteRequest{Action: "create", Title: "Title", Content: strings.Repeat("body", i+1)})
	}
	first := doNote(t, l, NoteRequest{Action: "list", Limit: 2})
	if len(first.Notes) != 2 || first.NextOffset == nil || *first.NextOffset != 2 || first.Notes[0].Content != "" {
		t.Fatal(first)
	}
	last := doNote(t, l, NoteRequest{Action: "list", Limit: 1, Offset: 2})
	if len(last.Notes) != 1 || last.NextOffset != nil {
		t.Fatal(last)
	}
	if got := doNote(t, l, NoteRequest{Action: "list", Offset: int(^uint(0) >> 1)}); len(got.Notes) != 0 || got.NextOffset != nil {
		t.Fatal(got)
	}
	n := first.Notes[0]
	invalid := []NoteRequest{
		{}, {Action: "run"}, {Action: "list", Limit: -1}, {Action: "list", Limit: 101}, {Action: "list", Offset: -1},
		{Action: "create", Title: "", Content: "body"}, {Action: "create", Title: "newline\ntitle", Content: "body"},
		{Action: "create", Title: strings.Repeat("a", 513), Content: "body"}, {Action: "create", Title: "title", Content: ""},
		{Action: "create", Title: "title", Content: "# title\n\n"}, {Action: "create", Title: "title", Content: string([]byte{255})},
		{Action: "create", Title: "title", Content: "NUL\x00body"}, {Action: "create", Title: "title", Content: strings.Repeat("x", 1<<20)},
		{Action: "create", Title: "title", Content: "body", Doc: "arbitrary.md"},
		{Action: "update", Doc: n.Doc, Revision: n.Revision, Title: "ignored?", Content: "body"},
		{Action: "update", Doc: n.Doc, Revision: "notsha", Content: "body"},
		{Action: "update", Doc: n.Doc, Revision: n.Revision}, {Action: "delete", Doc: n.Doc},
		{Action: "read", Doc: n.Doc, Content: "ignored?"}, {Action: "list", Source: "unknown"},
	}
	for _, r := range invalid {
		if resp, err := l.Note(context.Background(), r); err == nil || resp.OK {
			t.Errorf("invalid request accepted: %.150v %.150v %v", r, resp, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, action := range []string{"create", "list", "read", "update", "delete", "restore"} {
		if _, err := l.Note(ctx, NoteRequest{Action: action}); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled %s: %v", action, err)
		}
	}
	rooted, err := os.OpenRoot(filepath.Join(root, "notes"))
	if err != nil {
		t.Fatal(err)
	}
	defer rooted.Close()
	release, err := noteLock(context.Background(), rooted)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	waiting, cancelWait := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancelWait()
	if _, err := l.Note(waiting, NoteRequest{Action: "read", Doc: n.Doc}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lock wait ignored cancellation: %v", err)
	}
	limited, err := New(Config{Sources: l.config.Sources, CacheDir: t.TempDir(), Limits: Limits{MaxFileBytes: 12}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := limited.Note(context.Background(), NoteRequest{Action: "create", Title: "LongTitle", Content: "body"}); err == nil {
		t.Fatal("canonical note ignored max_file_bytes")
	}
}

func TestNotesSharedLockDifferentCaches(t *testing.T) {
	l, root, _ := noteFixture(t)
	n := doNote(t, l, NoteRequest{Action: "create", Title: "Race", Content: "body"}).Notes[0]
	other, err := New(Config{Sources: l.config.Sources, CacheDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i, lib := range []*Library{l, other} {
		wg.Add(1)
		go func(i int, lib *Library) {
			defer wg.Done()
			_, err := lib.Note(context.Background(), NoteRequest{Action: "update", Doc: n.Doc, Revision: n.Revision, Content: strings.Repeat("winner", i+1)})
			results <- err
		}(i, lib)
	}
	wg.Wait()
	close(results)
	wins, conflicts := 0, 0
	for err := range results {
		if err == nil {
			wins++
		} else if errors.Is(err, ErrNoteConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("same-source different-cache updates: wins=%d conflicts=%d root=%s", wins, conflicts, root)
	}
}

func TestNotesProcessHelper(t *testing.T) {
	if os.Getenv("DOC_LIBRARY_NOTE_HELPER") != "1" {
		return
	}
	l, err := New(Config{Sources: []Source{{ID: "shared", Root: os.Getenv("DOC_NOTE_ROOT"), NotesDir: "notes"}}, CacheDir: os.Getenv("DOC_NOTE_CACHE")})
	if err == nil {
		_, err = l.Note(context.Background(), NoteRequest{Action: "update", Doc: os.Getenv("DOC_NOTE_DOC"), Revision: os.Getenv("DOC_NOTE_REV"), Content: os.Getenv("DOC_NOTE_CONTENT")})
	}
	if errors.Is(err, ErrNoteConflict) {
		os.Exit(3)
	}
	if err != nil {
		_, _ = os.Stderr.WriteString(err.Error())
		os.Exit(4)
	}
	os.Exit(0)
}

func TestNotesConcurrentProcessesOneWinner(t *testing.T) {
	l, root, _ := noteFixture(t)
	n := doNote(t, l, NoteRequest{Action: "create", Title: "Processes", Content: "body"}).Notes[0]
	commands := make([]*exec.Cmd, 2)
	for i := range commands {
		cmd := exec.Command(os.Args[0], "-test.run=^TestNotesProcessHelper$")
		cmd.Env = append(os.Environ(), "DOC_LIBRARY_NOTE_HELPER=1", "DOC_NOTE_ROOT="+root, "DOC_NOTE_CACHE="+t.TempDir(), "DOC_NOTE_DOC="+n.Doc, "DOC_NOTE_REV="+n.Revision, "DOC_NOTE_CONTENT="+strings.Repeat("process", i+1))
		commands[i] = cmd
		if err := cmd.Start(); err != nil {
			for _, started := range commands[:i] {
				_ = started.Process.Kill()
				_ = started.Wait()
			}
			t.Fatal(err)
		}
	}
	wins, conflicts := 0, 0
	for _, cmd := range commands {
		err := cmd.Wait()
		if err == nil {
			wins++
		} else if cmd.ProcessState.ExitCode() == 3 {
			conflicts++
		} else {
			t.Errorf("process update failed: %v", err)
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("process revision guard: wins=%d conflicts=%d", wins, conflicts)
	}
	// A fresh library using another cache sees the committed winner.
	fresh, err := New(Config{Sources: l.config.Sources, CacheDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	got := doNote(t, fresh, NoteRequest{Action: "read", Doc: n.Doc}).Notes[0]
	if got.Revision == n.Revision || (got.Content != "process" && got.Content != "processprocess") {
		t.Fatal(got)
	}
}

func TestNotesSchemaSeparateAndLegacyNamespace(t *testing.T) {
	s := NoteSchema()
	if len(s["properties"].(map[string]any)) != 8 || s["additionalProperties"] != false || !reflect.DeepEqual(s["required"], []string{"action"}) {
		t.Fatalf("unexpected notes tool schema: %#v", s)
	}
	query := Schema()["request"].(map[string]any)["properties"].(map[string]any)
	for _, field := range []string{"action", "title", "content", "revision"} {
		if query[field] != nil {
			t.Fatalf("query schema grew notes field %s", field)
		}
	}
	// Existing source JSON field order/tags stay byte-compatible when omitted.
	b, err := json.Marshal(Source{ID: "s", Root: "/root", Include: []string{"*.md"}, Exclude: []string{"private"}, Extensions: []string{".md"}, Weight: 1})
	if err != nil || string(b) != `{"id":"s","root":"/root","include":["*.md"],"exclude":["private"],"extensions":[".md"],"weight":1}` {
		t.Fatalf("legacy source serialization changed: %s %v", b, err)
	}
}
