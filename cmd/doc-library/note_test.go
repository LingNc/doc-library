package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	doclibrary "doc-library/pkg/doclibrary"
)

func TestNoteCLIFileAndStdinCRUD(t *testing.T) {
	root := t.TempDir()
	notesDir := filepath.Join(root, "notes")
	if err := os.MkdirAll(notesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configDir := t.TempDir()
	config := filepath.Join(configDir, "library.yaml")
	configBody := "sources:\n  - id: writable\n    root: " + root + "\n    notes_dir: notes\ncache_dir: " + filepath.Join(configDir, "cache") + "\n"
	if err := os.WriteFile(config, []byte(configBody), 0o600); err != nil {
		t.Fatal(err)
	}
	contentFile := filepath.Join(t.TempDir(), "note.md")
	if err := os.WriteFile(contentFile, []byte("A note body.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := []string{"note", "--config", config}
	run := func(args []string, input string, wantExit int) map[string]any {
		t.Helper()
		cmd := cliProcess(t, append(append([]string(nil), base...), args...), input)
		if cmd.ProcessState.ExitCode() != wantExit {
			t.Fatalf("args=%v exit=%d want=%d stdout=%s stderr=%s", args, cmd.ProcessState.ExitCode(), wantExit, cmd.Stdout, cmd.Stderr)
		}
		var value map[string]any
		if err := json.Unmarshal(cmd.Stdout, &value); err != nil {
			t.Fatalf("invalid response for %v: %s (%v)", args, cmd.Stdout, err)
		}
		return value
	}

	created := run([]string{"--action", "create", "--title", "CLI note", "--content-file", contentFile}, "", 0)
	if created["version"] != "doc-library-notes/1" || created["ok"] != true {
		t.Fatalf("unexpected create response: %#v", created)
	}
	note := firstNote(t, created)
	doc := note["doc"].(string)
	revision := note["revision"].(string)
	if note["source"] != "writable" || !strings.HasSuffix(doc, ".md") {
		t.Fatalf("create did not return source and root-relative Markdown path: %#v", note)
	}

	duplicate := run([]string{"--action", "create", "--title", "CLI note", "--content-file", contentFile}, "", 0)
	if duplicate["deduplicated"] != true {
		t.Fatalf("identical create was not reported as deduplicated: %#v", duplicate)
	}

	readRequest := filepath.Join(t.TempDir(), "read.json")
	if err := os.WriteFile(readRequest, []byte(`{"action":"read","source":"writable","doc":"`+doc+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	read := run([]string{"--request", readRequest}, "", 0)
	if firstNote(t, read)["content"] == "" {
		t.Fatalf("read omitted note body: %#v", read)
	}

	updated := run([]string{"--stdin"}, `{"action":"update","source":"writable","doc":"`+doc+`","revision":"`+revision+`","content":"# CLI note\nUpdated body.\n"}`, 0)
	updatedNote := firstNote(t, updated)
	updatedRevision := updatedNote["revision"].(string)
	if updatedRevision == revision {
		t.Fatalf("update did not advance revision: %#v", updatedNote)
	}

	deleted := run([]string{"--action", "delete", "--source", "writable", "--doc", doc, "--revision", updatedRevision}, "", 0)
	deletedNote := firstNote(t, deleted)
	if deletedNote["deleted"] != true {
		t.Fatalf("delete did not mark note deleted: %#v", deletedNote)
	}
	restored := run([]string{"--action", "restore", "--source", "writable", "--doc", doc, "--revision", deletedNote["revision"].(string)}, "", 0)
	if firstNote(t, restored)["deleted"] == true {
		t.Fatalf("restore did not clear deleted state: %#v", restored)
	}
	listed := run([]string{"--action", "list", "--limit", "10"}, "", 0)
	if len(listed["notes"].([]any)) != 1 {
		t.Fatalf("list returned wrong number of notes: %#v", listed)
	}
}

func TestNoteCLIJSONLContinuesAfterStaleRevision(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(t.TempDir(), "library.yaml")
	body := "sources:\n  - id: writable\n    root: " + root + "\n    notes_dir: notes\n"
	if err := os.WriteFile(config, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	create := cliProcess(t, []string{"note", "--config", config, "--action", "create", "--title", "JSONL note", "--content", "Body."}, "")
	if create.ProcessState.ExitCode() != 0 {
		t.Fatalf("create failed: %s", create.Stdout)
	}
	var created map[string]any
	if err := json.Unmarshal(create.Stdout, &created); err != nil {
		t.Fatal(err)
	}
	note := firstNote(t, created)
	doc := note["doc"].(string)
	input := `{"action":"update","source":"writable","doc":"` + doc + `","revision":"stale","content":"changed"}` + "\n" + `{"action":"list","limit":10}` + "\n"
	result := cliProcess(t, []string{"note", "--config", config, "--jsonl"}, input)
	if result.ProcessState.ExitCode() != 1 {
		t.Fatalf("expected isolated JSONL error exit 1, got %d: %s", result.ProcessState.ExitCode(), result.Stdout)
	}
	lines := strings.Split(strings.TrimSpace(string(result.Stdout)), "\n")
	if len(lines) != 2 {
		t.Fatalf("wanted an error plus following success response: %s", result.Stdout)
	}
	var first, second map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatal(err)
	}
	if first["version"] != "doc-library-notes/1" || first["ok"] != false || second["ok"] != true {
		t.Fatalf("JSONL line isolation/protocol mismatch: %s", result.Stdout)
	}
}

func TestNoteCLIRejectsReadOnlySourceButQueriesRemainAvailable(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "guide.md"), []byte("query fixture text"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(t.TempDir(), "library.yaml")
	body := "sources:\n  - id: readonly\n    root: " + root + "\n"
	if err := os.WriteFile(config, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	note := cliProcess(t, []string{"note", "--config", config, "--action", "create", "--title", "Denied", "--content", "Body"}, "")
	if note.ProcessState.ExitCode() != 2 || !strings.Contains(string(note.Stdout), `"ok":false`) {
		t.Fatalf("read-only source accepted note write: exit=%d stdout=%s", note.ProcessState.ExitCode(), note.Stdout)
	}
	query := cliProcess(t, []string{"--config", config, "--mode", "search", "--query", "fixture"}, "")
	if query.ProcessState.ExitCode() != 0 {
		t.Fatalf("read-only query regressed: exit=%d stdout=%s stderr=%s", query.ProcessState.ExitCode(), query.Stdout, query.Stderr)
	}
}

func TestNoteRequestIsStrictAndIndependent(t *testing.T) {
	for _, input := range []string{`null`, `{"mode":"search"}`, `{"action":"list","source":1}`, `{} {}`} {
		if _, err := decodeNoteRequest(strings.NewReader(input), doclibrary.NoteRequest{}); err == nil {
			t.Errorf("accepted invalid note request %s", input)
		}
	}
}

func firstNote(t *testing.T, response map[string]any) map[string]any {
	t.Helper()
	items, ok := response["notes"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("expected exactly one note: %#v", response)
	}
	item, ok := items[0].(map[string]any)
	if !ok {
		t.Fatalf("note is not an object: %#v", items[0])
	}
	return item
}
