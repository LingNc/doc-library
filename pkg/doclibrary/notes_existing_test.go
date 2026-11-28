package doclibrary

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Externally authored Markdown in nested directories belongs to the shared
// notes collection too. Empty Markdown must remain recoverable after deletion.
func TestNotesExistingNestedAndEmptyMarkdown(t *testing.T) {
	l, root, _ := noteFixture(t)
	dir := filepath.Join(root, "notes", "another-author")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nested.md", "empty.md"} {
		text := "# Nested\n\nexternalauthor"
		if name == "empty.md" {
			text = ""
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	listed := doNote(t, l, NoteRequest{Action: "list"})
	if len(listed.Notes) != 2 {
		t.Fatalf("nested Markdown omitted or official included: %#v", listed)
	}
	n := doNote(t, l, NoteRequest{Action: "read", Doc: "notes/another-author/empty.md"}).Notes[0]
	deleted := doNote(t, l, NoteRequest{Action: "delete", Doc: n.Doc, Revision: n.Revision}).Notes[0]
	if got := doNote(t, l, NoteRequest{Action: "read", Doc: n.Doc}); !got.Notes[0].Deleted || got.Notes[0].Content != "" {
		t.Fatal(got)
	}
	restored := doNote(t, l, NoteRequest{Action: "restore", Doc: deleted.Doc, Revision: deleted.Revision}).Notes[0]
	if restored != n {
		t.Fatal(restored)
	}
	if _, err := l.Execute(context.Background(), Request{Mode: "read", Doc: "notes/another-author/nested.md"}); err != nil {
		t.Fatal(err)
	}
}
