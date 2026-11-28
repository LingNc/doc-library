package doclibrary

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"
	"unicode"
)

const NotesVersion = "doc-library-notes/1"

// ErrNoteConflict means that a revision no longer matches the current note.
var ErrNoteConflict = errors.New("note revision conflict")

// NoteRequest is deliberately separate from the query Request and its schema.
// Create takes a title and Markdown body. Update takes the full Markdown text
// and rejects Title. Update, delete and restore require a SHA-256 revision.
type NoteRequest struct {
	Action   string `json:"action"`
	Source   string `json:"source,omitempty"`
	Doc      string `json:"doc,omitempty"`
	Title    string `json:"title,omitempty"`
	Content  string `json:"content,omitempty"`
	Revision string `json:"revision,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Offset   int    `json:"offset,omitempty"`
}

type Note struct {
	Source   string `json:"source"`
	Doc      string `json:"doc"`
	Title    string `json:"title"`
	Content  string `json:"content,omitempty"`
	Revision string `json:"revision"`
	Deleted  bool   `json:"deleted,omitempty"`
}

type NoteResponse struct {
	Version      string `json:"version"`
	OK           bool   `json:"ok"`
	Action       string `json:"action"`
	Notes        []Note `json:"notes"`
	NextOffset   *int   `json:"next_offset,omitempty"`
	Deduplicated bool   `json:"deduplicated,omitempty"`
}

// NoteSchema returns the eight-parameter notes tool input schema.
func NoteSchema() map[string]any {
	s := schemaType(reflect.TypeOf(NoteRequest{}))
	p := s["properties"].(map[string]any)
	p["action"].(map[string]any)["enum"] = []string{"create", "list", "read", "update", "delete", "restore"}
	p["title"].(map[string]any)["description"] = "Create only: single-line title (maximum 512 UTF-8 bytes)."
	p["content"].(map[string]any)["description"] = "Create: Markdown body; update: full Markdown text. Maximum 1 MiB or configured max_file_bytes, whichever is smaller."
	p["doc"].(map[string]any)["description"] = "Source-root-relative Markdown path returned by this API; never an absolute path."
	p["revision"].(map[string]any)["description"] = "SHA-256 from read/create/update for update/delete, or deleted revision from delete/read for restore."
	p["source"].(map[string]any)["description"] = "May be omitted only when exactly one source declares notes_dir."
	p["limit"].(map[string]any)["minimum"] = 0
	p["limit"].(map[string]any)["maximum"] = 100
	p["offset"].(map[string]any)["minimum"] = 0
	return s
}

// validateNotesSource never creates directories. Generated names use 96 random
// bits. Policy is checked here with a representative name and again per write.
func validateNotesSource(s Source, c Config) error {
	if s.NotesDir == "" {
		return nil
	}
	dir, err := cleanDoc(s.NotesDir)
	if err != nil || dir == "." || dir != s.NotesDir {
		return fmt.Errorf("must be a clean, non-root, slash-separated relative directory")
	}
	for _, part := range strings.Split(dir, "/") {
		if part == ".history" || part == ".lock" || strings.HasPrefix(part, ".doc-library-preview-") || strings.HasPrefix(part, ".doc-library-note-tmp-") {
			return fmt.Errorf("reserved directory component")
		}
	}
	base := filepath.Join(s.Root, filepath.FromSlash(dir))
	if c.CacheMode != "off" && inside(c.CacheDir, base) {
		return fmt.Errorf("must not be inside cache_dir")
	}
	if !allowed(s, path.Join(dir, "note-000000000000000000000000.md")) {
		return fmt.Errorf("generated .md files must satisfy source include/exclude/extensions")
	}
	r, err := os.OpenRoot(s.Root)
	if err != nil {
		return err
	}
	defer r.Close()
	if err := noteCheckPath(r, dir, true); err != nil {
		return err
	}
	if st, err := r.Lstat(filepath.FromSlash(dir)); err == nil && !st.IsDir() {
		return fmt.Errorf("must name a directory")
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// noteCheckPath rejects all symlinks, including in-root aliases. OpenRoot then
// constrains actual operations even if a component is replaced concurrently.
func noteCheckPath(root *os.Root, name string, missing bool) error {
	parts := strings.Split(filepath.ToSlash(name), "/")
	for i := range parts {
		p := strings.Join(parts[:i+1], "/")
		st, err := root.Lstat(filepath.FromSlash(p))
		if missing && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("notes paths must not contain symlinks: %s", p)
		}
		if i < len(parts)-1 && !st.IsDir() {
			return fmt.Errorf("notes path component is not a directory: %s", p)
		}
	}
	return nil
}

// noteOpenDir pins and verifies each directory before using it. Comparing the
// opened inode to Lstat prevents a concurrent symlink swap from redirecting an
// operation to another in-root directory, in addition to Root's escape guard.
func noteOpenDir(root *os.Root, name string, create bool) (*os.Root, error) {
	current, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(filepath.ToSlash(name), "/") {
		if part == "." {
			continue
		}
		st, err := current.Lstat(part)
		if errors.Is(err, fs.ErrNotExist) && create {
			if err = current.Mkdir(part, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
				current.Close()
				return nil, err
			}
			st, err = current.Lstat(part)
		}
		if err != nil {
			current.Close()
			return nil, err
		}
		if !st.IsDir() {
			current.Close()
			return nil, fmt.Errorf("notes directory must not be a symlink or file: %s", part)
		}
		next, err := current.OpenRoot(part)
		current.Close()
		if err != nil {
			return nil, err
		}
		pinned, err := next.Stat(".")
		if err != nil || !os.SameFile(st, pinned) {
			next.Close()
			return nil, fmt.Errorf("notes directory changed while opening: %s", part)
		}
		current = next
	}
	return current, nil
}

func noteMkdir(root *os.Root, name string) error {
	dir, err := noteOpenDir(root, name, true)
	if err != nil {
		return err
	}
	return dir.Close()
}

func (l *Library) noteSource(id string) (Source, error) {
	var selected []Source
	for _, s := range l.config.Sources {
		if id != "" && s.ID != id {
			continue
		}
		if s.NotesDir == "" {
			if id != "" {
				return Source{}, fmt.Errorf("source %s is read-only (notes_dir is empty)", id)
			}
			continue
		}
		selected = append(selected, s)
	}
	if len(selected) != 1 {
		return Source{}, fmt.Errorf("source must identify exactly one writable source; matched %d", len(selected))
	}
	return selected[0], nil
}

func (l *Library) noteMaxBytes() int64 { return min(l.config.Limits.MaxFileBytes, 1<<20) }

func (l *Library) validateNoteText(text string) error {
	if int64(len(text)) > l.noteMaxBytes() {
		return fmt.Errorf("note content exceeds %d bytes", l.noteMaxBytes())
	}
	if strings.TrimSpace(text) == "" || !isText([]byte(text)) {
		return fmt.Errorf("content must be nonempty UTF-8 Markdown without NUL")
	}
	return nil
}

// Create preserves body bytes except for an optional identical first H1 and
// its following blank separator. The canonical result is '# title\n\n'+body.
func (l *Library) createNoteText(title, body string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" || len(title) > 512 || !isText([]byte(title)) || strings.ContainsFunc(title, unicode.IsControl) {
		return "", fmt.Errorf("title must be a single nonempty line of at most 512 UTF-8 bytes")
	}
	if err := l.validateNoteText(body); err != nil {
		return "", err
	}
	first, rest, hasNL := strings.Cut(body, "\n")
	if strings.TrimSuffix(first, "\r") == "# "+title {
		body = ""
		if hasNL {
			body = rest
			if strings.HasPrefix(body, "\r\n") {
				body = body[2:]
			} else {
				body = strings.TrimPrefix(body, "\n")
			}
		}
		if strings.TrimSpace(body) == "" {
			return "", fmt.Errorf("create requires a Markdown body after the title")
		}
	}
	text := "# " + title + "\n\n" + body
	return text, l.validateNoteText(text)
}

func makeNote(s Source, doc string, data []byte) Note {
	title := strings.TrimSuffix(path.Base(doc), path.Ext(doc))
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "# ") {
			title = truncate(strings.TrimSpace(line[2:]), 512)
			break
		}
	}
	return Note{Source: s.ID, Doc: doc, Title: title, Content: string(data), Revision: hashBytes(data)}
}

func (l *Library) noteDoc(s Source, doc string) (string, error) {
	clean, err := cleanDoc(doc)
	if err != nil || clean != doc || !strings.HasPrefix(doc, s.NotesDir+"/") || !strings.EqualFold(path.Ext(doc), ".md") || !allowed(s, doc) || l.reservedPath(filepath.Join(s.Root, filepath.FromSlash(doc))) {
		return "", fmt.Errorf("doc must be an allowed Markdown file within source %s notes_dir", s.ID)
	}
	return strings.TrimPrefix(doc, s.NotesDir+"/"), nil
}

func noteRandom() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func noteOpenRead(root *os.Root, name string) (*os.File, error) {
	parent, err := noteOpenDir(root, path.Dir(name), false)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	name = path.Base(name)
	checked, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !checked.Mode().IsRegular() {
		return nil, fmt.Errorf("document must be a regular file without symlinks")
	}
	f, err := parent.Open(name)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !os.SameFile(checked, st) || !st.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("document changed while opening: %s", name)
	}
	return f, nil
}

func noteRead(root *os.Root, name string, maxBytes int64) ([]byte, error) {
	f, err := noteOpenRead(root, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() > maxBytes {
		return nil, fmt.Errorf("note is not a regular file or exceeds %d bytes", maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes || !isText(data) {
		return nil, fmt.Errorf("note exceeds size limit or is not UTF-8 text")
	}
	return data, nil
}

// All transactions lock this inode in the source, independent of cache paths.
// Never remove the lock file: doing so would split advisory lock ownership.
func noteLock(ctx context.Context, root *os.Root) (func(), error) {
	if err := noteCheckPath(root, ".lock", true); err != nil {
		return nil, err
	}
	f, err := root.OpenFile(".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("notes lock must be a regular file: %v", err)
	}
	for {
		if err := ctx.Err(); err != nil {
			f.Close()
			return nil, err
		}
		locked, err := tryFileLock(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		if locked {
			return func() { _ = f.Close() }, nil
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (l *Library) noteList(ctx context.Context, s Source, root *os.Root) ([]Note, error) {
	var notes []Note
	err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == ".history" || name == ".lock" {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 || entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		doc := path.Join(s.NotesDir, name)
		if _, err := l.noteDoc(s, doc); err != nil {
			return nil
		}
		data, err := noteRead(root, name, l.noteMaxBytes())
		if err != nil {
			return err
		}
		n := makeNote(s, doc, data)
		n.Content = ""
		notes = append(notes, n)
		return nil
	})
	sort.Slice(notes, func(i, j int) bool { return notes[i].Doc < notes[j].Doc })
	return notes, err
}

// noteAtomic stages bytes within a pinned destination directory. The reserved
// prefix keeps temporary bytes out of queries regardless of source allowlists.
// Rename replaces the directory entry, leaving hard-linked originals intact.
func noteAtomic(ctx context.Context, root *os.Root, name string, data []byte) error {
	parent, err := noteOpenDir(root, path.Dir(name), false)
	if err != nil {
		return err
	}
	defer parent.Close()
	name = path.Base(name)
	if st, err := parent.Lstat(name); err == nil && !st.Mode().IsRegular() {
		return fmt.Errorf("note target must be a regular file without symlinks")
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	id, err := noteRandom()
	if err != nil {
		return err
	}
	tmp := ".doc-library-note-tmp-" + id
	f, err := parent.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer parent.Remove(tmp)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return parent.Rename(tmp, name)
}

func noteArchive(ctx context.Context, root *os.Root, doc string, data []byte) error {
	dir := ".history/revisions/" + hashBytes([]byte(doc))
	if err := noteMkdir(root, dir); err != nil {
		return err
	}
	name := dir + "/" + hashBytes(data) + ".md"
	if old, err := noteRead(root, name, int64(len(data))); err == nil {
		if string(old) != string(data) {
			return fmt.Errorf("note history revision has different content")
		}
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// Held source lock ensures immutable archive names are never overwritten.
	return noteAtomic(ctx, root, name, data)
}

func noteTombstone(doc string) string { return ".history/deleted/" + hashBytes([]byte(doc)) + ".json" }

func (l *Library) deletedNote(root *os.Root, s Source, doc string) (Note, error) {
	data, err := noteRead(root, noteTombstone(doc), l.noteMaxBytes()*6+16384)
	if err != nil {
		return Note{}, err
	}
	var n Note
	if err = json.Unmarshal(data, &n); err != nil || n.Source != s.ID || n.Doc != doc || !n.Deleted || n.Revision != hashBytes([]byte(n.Content)) {
		return Note{}, fmt.Errorf("invalid deleted note metadata")
	}
	if int64(len(n.Content)) > l.noteMaxBytes() || !isText([]byte(n.Content)) {
		return Note{}, fmt.Errorf("deleted note exceeds size limit or is not UTF-8 text")
	}
	return n, nil
}

// Note performs Markdown CRUD only in an explicitly configured notes directory.
// All callers share notes regardless of author. Read returns deleted content when
// a tombstone exists; its Doc and Revision are the restore handle. List excludes
// content and deleted notes. Saves never increase query frequency.
func (l *Library) Note(ctx context.Context, r NoteRequest) (NoteResponse, error) {
	resp := NoteResponse{Version: NotesVersion, Action: r.Action, Notes: []Note{}}
	if err := ctx.Err(); err != nil {
		return resp, err
	}
	switch r.Action {
	case "create", "list", "read", "update", "delete", "restore":
	default:
		return resp, fmt.Errorf("unknown note action %q", r.Action)
	}
	if r.Limit < 0 || r.Limit > 100 || r.Offset < 0 {
		return resp, fmt.Errorf("note limit must be 0..100 and offset nonnegative")
	}
	if len(r.Source) > 4096 || len(r.Doc) > 4096 {
		return resp, fmt.Errorf("note source/doc exceeds 4096 bytes")
	}
	if r.Action != "create" && r.Title != "" {
		return resp, fmt.Errorf("title is only accepted for create; update uses full Markdown content")
	}
	if r.Action != "create" && r.Action != "update" && r.Content != "" {
		return resp, fmt.Errorf("content is only accepted for create/update")
	}
	if r.Action == "create" || r.Action == "list" {
		if r.Doc != "" || r.Revision != "" {
			return resp, fmt.Errorf("create/list do not accept doc or revision")
		}
	}
	var text string
	var err error
	if r.Action == "create" {
		text, err = l.createNoteText(r.Title, r.Content)
	} else if r.Action == "update" {
		text = r.Content
		err = l.validateNoteText(text)
	}
	if err != nil {
		return resp, err
	}
	if r.Action == "update" || r.Action == "delete" || r.Action == "restore" {
		b, e := hex.DecodeString(r.Revision)
		if e != nil || len(b) != 32 || strings.ToLower(r.Revision) != r.Revision {
			return resp, fmt.Errorf("revision must be a lowercase SHA-256")
		}
	}
	s, err := l.noteSource(r.Source)
	if err != nil {
		return resp, err
	}
	var name string
	if r.Action != "create" && r.Action != "list" {
		name, err = l.noteDoc(s, r.Doc)
		if err != nil {
			return resp, err
		}
	}
	sourceRoot, err := os.OpenRoot(s.Root)
	if err != nil {
		return resp, err
	}
	defer sourceRoot.Close()
	write := r.Action != "read" && r.Action != "list"
	root, err := noteOpenDir(sourceRoot, s.NotesDir, write)
	if errors.Is(err, fs.ErrNotExist) && r.Action == "list" {
		resp.OK = true
		return resp, nil
	}
	if err != nil {
		return resp, err
	}
	defer root.Close()
	release, err := noteLock(ctx, root)
	if err != nil {
		return resp, err
	}
	defer release()
	if err = ctx.Err(); err != nil {
		return resp, err
	}
	switch r.Action {
	case "list", "create":
		notes, err := l.noteList(ctx, s, root)
		if err != nil {
			return resp, err
		}
		if r.Action == "list" {
			limit := r.Limit
			if limit == 0 {
				limit = 100
			}
			start := min(r.Offset, len(notes))
			end := start + min(limit, len(notes)-start)
			for _, n := range notes[start:end] {
				n.Content = ""
				resp.Notes = append(resp.Notes, n)
			}
			if end < len(notes) {
				resp.NextOffset = &end
			}
		} else {
			digest := hashBytes([]byte(text))
			for _, n := range notes {
				if n.Revision != digest {
					continue
				}
				data, err := noteRead(root, strings.TrimPrefix(n.Doc, s.NotesDir+"/"), l.noteMaxBytes())
				if err != nil {
					return resp, err
				}
				if string(data) == text {
					n.Content = text
					resp.Notes, resp.Deduplicated, resp.OK = []Note{n}, true, true
					return resp, nil
				}
			}
			id, err := noteRandom()
			if err != nil {
				return resp, err
			}
			name = "note-" + id + ".md"
			doc := path.Join(s.NotesDir, name)
			if _, err = l.noteDoc(s, doc); err != nil {
				return resp, err
			}
			if _, err = root.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
				return resp, fmt.Errorf("generated note path already exists")
			}
			if err = noteAtomic(ctx, root, name, []byte(text)); err != nil {
				return resp, err
			}
			resp.Notes = []Note{makeNote(s, doc, []byte(text))}
		}
	case "read", "update", "delete":
		data, err := noteRead(root, name, l.noteMaxBytes())
		if errors.Is(err, fs.ErrNotExist) && r.Action == "read" {
			n, e := l.deletedNote(root, s, r.Doc)
			if e != nil {
				return resp, e
			}
			resp.Notes = []Note{n}
			break
		}
		if err != nil {
			return resp, err
		}
		n := makeNote(s, r.Doc, data)
		if r.Action == "read" {
			resp.Notes = []Note{n}
			break
		}
		if n.Revision != r.Revision {
			return resp, ErrNoteConflict
		}
		if err = noteArchive(ctx, root, r.Doc, data); err != nil {
			return resp, err
		}
		if r.Action == "update" {
			if err = noteAtomic(ctx, root, name, []byte(text)); err != nil {
				return resp, err
			}
			n = makeNote(s, r.Doc, []byte(text))
		} else {
			n.Deleted = true
			if err = noteMkdir(root, ".history/deleted"); err != nil {
				return resp, err
			}
			b, err := json.Marshal(n)
			if err != nil {
				return resp, err
			}
			if err = noteAtomic(ctx, root, noteTombstone(r.Doc), b); err != nil {
				return resp, err
			}
			if err = ctx.Err(); err != nil {
				return resp, err
			}
			if err = root.Remove(filepath.FromSlash(name)); err != nil {
				return resp, err
			}
		}
		resp.Notes = []Note{n}
	case "restore":
		if err = noteCheckPath(root, name, true); err != nil {
			return resp, err
		}
		if _, err = root.Lstat(filepath.FromSlash(name)); !errors.Is(err, fs.ErrNotExist) {
			return resp, fmt.Errorf("%w: restore target already exists", ErrNoteConflict)
		}
		n, err := l.deletedNote(root, s, r.Doc)
		if err != nil {
			return resp, err
		}
		if n.Revision != r.Revision {
			return resp, ErrNoteConflict
		}
		if err = noteAtomic(ctx, root, name, []byte(n.Content)); err != nil {
			return resp, err
		}
		// A leftover tombstone after process death is harmless: live content wins,
		// and a later delete replaces the pointer after archiving its revision.
		if err = root.Remove(filepath.FromSlash(noteTombstone(r.Doc))); err != nil {
			return resp, err
		}
		n.Deleted = false
		resp.Notes = []Note{n}
	}
	resp.OK = true
	return resp, nil
}
