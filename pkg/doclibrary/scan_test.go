package doclibrary

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
)

type scanTestEntry struct {
	name string
	mode fs.FileMode
}

func (e scanTestEntry) Name() string               { return e.name }
func (e scanTestEntry) IsDir() bool                { return e.mode.IsDir() }
func (e scanTestEntry) Type() fs.FileMode          { return e.mode.Type() }
func (e scanTestEntry) Info() (fs.FileInfo, error) { return nil, errors.New("unexpected Info call") }

func TestWalkScopedPrunesAndIgnoresDescendantDisappearance(t *testing.T) {
	root := t.TempDir()
	var visited []string
	walk := func(path string, fn fs.WalkDirFunc) error {
		rootEntry := scanTestEntry{name: "root", mode: fs.ModeDir}
		if err := fn(path, rootEntry, nil); err != nil {
			return err
		}
		irrelevant := filepath.Join(path, "irrelevant")
		if err := fn(irrelevant, scanTestEntry{name: "irrelevant", mode: fs.ModeDir}, nil); err != fs.SkipDir {
			t.Fatalf("irrelevant subtree was not pruned: %v", err)
		}
		target := filepath.Join(path, "target")
		if err := fn(target, scanTestEntry{name: "target", mode: fs.ModeDir}, nil); err != nil {
			return err
		}
		file := filepath.Join(target, "doc.md")
		if err := fn(file, scanTestEntry{name: "doc.md"}, nil); err != nil {
			return err
		}
		return fn(filepath.Join(path, "vanished"), nil, &fs.PathError{Op: "readdir", Path: filepath.Join(path, "vanished"), Err: fs.ErrNotExist})
	}
	visit := func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		visited = append(visited, filepath.ToSlash(rel))
		return nil
	}
	if err := walkScoped(root, "target/doc.md", walk, visit); err != nil {
		t.Fatal(err)
	}
	want := []string{".", "target", "target/doc.md"}
	if !reflect.DeepEqual(visited, want) {
		t.Fatalf("visited = %#v, want %#v", visited, want)
	}
}

func TestWalkScopedPreservesRootAndOtherErrors(t *testing.T) {
	for _, tc := range []struct {
		name          string
		err           error
		descendant    bool
		directoryRead bool
		wantError     bool
	}{
		{name: "missing root", err: fs.ErrNotExist, wantError: true},
		{name: "root permission denied", err: fs.ErrPermission, wantError: true},
		{name: "descendant permission denied", err: fs.ErrPermission, descendant: true, wantError: true},
		{name: "descendant EIO", err: syscall.EIO, descendant: true, wantError: true},
		{name: "directory read ENOENT with entry", err: fs.ErrNotExist, descendant: true, directoryRead: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			walk := func(path string, fn fs.WalkDirFunc) error {
				if tc.descendant {
					if err := fn(path, scanTestEntry{name: "root", mode: fs.ModeDir}, nil); err != nil {
						return err
					}
					childPath := filepath.Join(path, "blocked")
					if tc.directoryRead {
						entry := scanTestEntry{name: "blocked", mode: fs.ModeDir}
						if err := fn(childPath, entry, nil); err != nil {
							return err
						}
						return fn(childPath, entry, tc.err)
					}
					return fn(childPath, nil, tc.err)
				}
				return fn(path, nil, tc.err)
			}
			err := walkScoped(root, ".", walk, func(string, fs.DirEntry, error) error { return nil })
			if tc.wantError {
				if !errors.Is(err, tc.err) {
					t.Fatalf("error = %v, want %v", err, tc.err)
				}
			} else if err != nil {
				t.Fatalf("error = %v, want nil", err)
			}
		})
	}
}

func TestScanReportsRootRemovedAfterLibraryCreation(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	doc := filepath.Join(root, "doc.md")
	if err := os.WriteFile(doc, []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	lib, err := New(Config{Sources: []Source{{ID: "s", Root: root}}, CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(doc); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.scan(context.Background(), lib.config.Sources, "."); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("scan after configured root removal error = %v, want fs.ErrNotExist", err)
	}
}

func TestScanScopeCancellationAndSymlinkBoundary(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "target.md"), []byte("allowed"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape.md")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	lib, err := New(Config{Sources: []Source{{ID: "s", Root: root, Extensions: []string{".md"}}}, CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	source := lib.config.Sources
	files, err := lib.scan(context.Background(), source, "target.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].doc != "target.md" {
		t.Fatalf("scoped scan = %#v", files)
	}
	allFiles, err := lib.scan(context.Background(), source, ".")
	if err != nil {
		t.Fatal(err)
	}
	if len(allFiles) != 1 || allFiles[0].doc != "target.md" {
		t.Fatalf("unscoped scan followed a symlink or found unexpected files: %#v", allFiles)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := lib.scan(ctx, source, "target.md"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled scan error = %v, want context.Canceled", err)
	}
}
