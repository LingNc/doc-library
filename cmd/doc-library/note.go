package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	doclibrary "doc-library/pkg/doclibrary"
	"gopkg.in/yaml.v3"
)

func runNote(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doc-library note", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var configPath, cacheDir, requestPath, action, source, doc, title, content, contentFile, revision string
	var requestStdin, jsonl bool
	var limit, offset int
	fs.StringVar(&configPath, "config", "", "JSON or YAML configuration file")
	fs.StringVar(&cacheDir, "cache-dir", "", "cache directory")
	fs.StringVar(&action, "action", "", "note action: create/list/read/update/delete/restore")
	fs.StringVar(&source, "source", "", "writable source id")
	fs.StringVar(&doc, "doc", "", "root-relative note path")
	fs.StringVar(&title, "title", "", "note title for create")
	fs.StringVar(&content, "content", "", "Markdown content")
	fs.StringVar(&contentFile, "content-file", "", "read Markdown content from file")
	fs.StringVar(&revision, "revision", "", "revision hash for update/delete/restore")
	fs.IntVar(&limit, "limit", 0, "list page size")
	fs.IntVar(&offset, "offset", 0, "list offset")
	fs.BoolVar(&requestStdin, "stdin", false, "read one strict note JSON request from stdin")
	fs.StringVar(&requestPath, "request", "", "read one strict note JSON request from file")
	fs.BoolVar(&jsonl, "jsonl", false, "read one strict note request per stdin line")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		noteError(stdout, action, err)
		return 2
	}
	if fs.NArg() != 0 {
		noteError(stdout, action, errors.New("note accepts options only"))
		return 2
	}
	if (requestPath != "" && (requestStdin || jsonl)) || (requestStdin && jsonl) {
		noteError(stdout, action, errors.New("--request, --stdin, and --jsonl are mutually exclusive"))
		return 2
	}
	if contentFile != "" {
		data, err := os.ReadFile(contentFile)
		if err != nil {
			noteError(stdout, action, fmt.Errorf("content-file: %w", err))
			return 2
		}
		content = string(data)
	}

	cfg, err := loadNoteConfig(configPath)
	if err != nil {
		noteError(stdout, action, err)
		return 2
	}
	if cacheDir != "" {
		cfg.CacheDir = absoluteFrom(cacheDir, "")
	}
	if cfg.CacheDir == "" {
		if env := os.Getenv("DOC_LIBRARY_CACHE"); env != "" {
			cfg.CacheDir = absoluteFrom(env, "")
		} else if base, e := os.UserCacheDir(); e == nil {
			cfg.CacheDir = filepath.Join(base, "doc-library")
		}
	}
	if cfg.CacheDir != "" && !filepath.IsAbs(cfg.CacheDir) {
		cfg.CacheDir = absoluteFrom(cfg.CacheDir, filepath.Dir(configPath))
	}
	lib, err := doclibrary.New(cfg)
	if err != nil {
		noteError(stdout, action, err)
		return 2
	}
	defaults := doclibrary.NoteRequest{Action: action, Source: source, Doc: doc, Title: title, Content: content, Revision: revision, Limit: limit, Offset: offset}
	if jsonl {
		return runNoteJSONL(lib, stdin, stdout, defaults)
	}
	var input io.Reader
	if requestPath != "" {
		f, err := os.Open(requestPath)
		if err != nil {
			noteError(stdout, action, err)
			return 2
		}
		defer f.Close()
		input = f
	} else if requestStdin {
		input = stdin
	}
	if input != nil {
		defaults, err = decodeNoteRequest(input, defaults)
		if err != nil {
			noteError(stdout, action, err)
			return 2
		}
	}
	response, err := executeNote(lib, defaults)
	if err != nil {
		noteError(stdout, defaults.Action, err)
		return 2
	}
	return writeJSON(stdout, response)
}

func loadNoteConfig(path string) (doclibrary.Config, error) {
	var cfg doclibrary.Config
	if path == "" {
		return cfg, errors.New("note requires --config with at least one writable source")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("config: %w", err)
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yaml", ".yml":
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if err = dec.Decode(&cfg); err == nil {
			var extra any
			if e := dec.Decode(&extra); e != io.EOF {
				if e == nil {
					err = errors.New("multiple YAML documents")
				} else {
					err = e
				}
			}
		}
	default:
		err = strictJSON(data, &cfg)
	}
	if err != nil {
		return cfg, fmt.Errorf("config: %w", err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return cfg, err
	}
	resolveConfigPaths(&cfg, filepath.Dir(abs))
	return cfg, nil
}

func decodeNoteRequest(r io.Reader, defaults doclibrary.NoteRequest) (doclibrary.NoteRequest, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxJSONLine+1))
	if err != nil {
		return defaults, err
	}
	if len(data) > maxJSONLine {
		return defaults, errors.New("note request exceeds 4 MiB")
	}
	var patch map[string]json.RawMessage
	if err := json.Unmarshal(data, &patch); err != nil {
		return defaults, err
	}
	if patch == nil {
		return defaults, errors.New("note request must be a JSON object")
	}
	base, _ := json.Marshal(defaults)
	var merged map[string]json.RawMessage
	_ = json.Unmarshal(base, &merged)
	for key, value := range patch {
		merged[key] = value
	}
	data, _ = json.Marshal(merged)
	var req doclibrary.NoteRequest
	if err := strictJSON(data, &req); err != nil {
		return defaults, err
	}
	return req, nil
}

func runNoteJSONL(lib *doclibrary.Library, input io.Reader, output io.Writer, defaults doclibrary.NoteRequest) int {
	reader := bufio.NewReaderSize(input, 64*1024)
	bad := false
	for {
		line, lineErr, done := readJSONLine(reader)
		if len(bytes.TrimSpace(line)) > 0 || lineErr != nil {
			var req doclibrary.NoteRequest
			var response doclibrary.NoteResponse
			if lineErr != nil {
				bad = true
				noteError(output, defaults.Action, lineErr)
			} else {
				req, lineErr = decodeNoteRequest(bytes.NewReader(line), defaults)
				if lineErr == nil {
					response, lineErr = executeNote(lib, req)
				}
				if lineErr != nil {
					bad = true
					noteError(output, req.Action, lineErr)
				} else if writeJSON(output, response) != 0 {
					bad = true
				}
			}
		}
		if done {
			break
		}
	}
	if bad {
		return 1
	}
	return 0
}

func executeNote(lib *doclibrary.Library, req doclibrary.NoteRequest) (doclibrary.NoteResponse, error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return lib.Note(ctx, req)
}

func noteError(w io.Writer, action string, err error) {
	_ = writeJSON(w, map[string]any{
		"version": doclibrary.NotesVersion,
		"ok":      false,
		"action":  action,
		"error":   map[string]string{"code": "invalid_request", "message": err.Error()},
	})
}
