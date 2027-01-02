// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package blockui

// File and directory access shared by the browser and the viewer.
import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/charmbracelet/x/ansi"
)

const (
	maxFileBytes = 8 << 20
	maxEntries   = 100000
)

type Item struct {
	Kind     string `json:"kind"`
	Name     string `json:"name,omitempty"`
	Path     string `json:"path,omitempty"`
	MIME     string `json:"mime,omitempty"`
	HostID   string `json:"host_id,omitempty"`
	Size     *int64 `json:"size,omitempty"`
	Modified string `json:"modified_at,omitempty"`
	Mode     string `json:"-"`
}

type Point struct {
	X int `json:"x"`
	Y int `json:"y"`
}

type Args struct {
	Path  string  `json:"path"`
	Name  *string `json:"name"`
	Text  *string `json:"text"`
	View  string  `json:"view"`
	Items []Item  `json:"items"`
	Index int     `json:"index"`
	At    *Point  `json:"at"`
}

// Effects run after the server has released the panel lock. A file
// action can reenter the server to open another panel, show a prompt,
// or update the clipboard of its owner.
type Effect struct {
	Folder     *Folder
	CancelRead bool
	Open       []Item
	Index      int
	Copy       string
	Close      bool
	Prompt     string
	Initial    string
	Path       string
	Drag       []Item
}

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control) {
			return ' '
		}
		return r
	}, s)
}

func Fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	return ansi.Truncate(clean(s), w, "")
}

func Header(left, right string, w int) string {
	r := Fit(right, w)
	l := Fit(left, max(0, w-ansi.StringWidth(r)-1))
	return l + strings.Repeat(" ", max(0, w-ansi.StringWidth(l)-ansi.StringWidth(r))) + r
}

func Home() string {
	home, _ := os.UserHomeDir()
	if home == "" {
		return "/"
	}
	return home
}

func Expand(path, dir string) string {
	if path == "~" {
		return Home()
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(Home(), rest)
	}
	if !filepath.IsAbs(path) {
		return filepath.Join(dir, path)
	}
	return filepath.Clean(path)
}

func shortPath(path string) string {
	if path == Home() {
		return "~"
	}
	if rest, ok := strings.CutPrefix(path, Home()+"/"); ok {
		return "~/" + rest
	}
	return path
}

func FileErr(err error) *proto.Error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return proto.Errorf("not_found", "%v", err)
	case errors.Is(err, os.ErrPermission):
		return proto.Errorf("refused", "%v", err)
	default:
		return proto.Errorf("conflict", "%v", err)
	}
}

func fileMIME(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".json":
		return "application/json"
	case ".md", ".markdown", ".mdx":
		return "text/markdown"
	case ".tsv":
		return "text/tab-separated-values"
	case ".csv":
		return "text/csv"
	case ".txt", ".log":
		return "text/plain"
	}
	mt, _, _ := mime.ParseMediaType(mime.TypeByExtension(ext))
	return mt
}

func describe(path string, st os.FileInfo) Item {
	v := Item{
		Name:     filepath.Base(path),
		Path:     path,
		Kind:     "file",
		MIME:     fileMIME(path),
		Modified: st.ModTime().Format(time.RFC3339Nano),
		Mode:     st.Mode().String()[1:],
	}
	if st.IsDir() {
		v.Kind = "directory"
		v.MIME = "inode/directory"
	} else if st.Mode().IsRegular() {
		n := st.Size()
		v.Size = &n
	} else {
		v.Kind = "other"
	}
	return v
}

func Read(path string, limit int64) ([]byte, bool, error) {
	return clientcore.ReadRegularFile(path, limit)
}

func Inspect(path string) (Item, error) {
	st, err := os.Stat(path)
	if err != nil {
		return Item{}, err
	}
	item := describe(path, st)
	if item.Kind == "other" {
		return Item{}, fmt.Errorf("%s is not a file or directory", path)
	}
	if item.MIME == "" {
		b, _, err := Read(path, 512)
		if err != nil {
			return Item{}, err
		}
		item.MIME, _, _ = mime.ParseMediaType(http.DetectContentType(b))
	}
	return item, nil
}

// Set on platforms that expose a placeholder flag in stat.
var dataless = func(os.FileInfo) bool { return false }

// Report a selection without hydrating a remote file. Links retain their
// own name and kind while reporting metadata from the target if present.
func selected(item Item) Item {
	st, err := os.Stat(item.Path)
	if err != nil {
		return item
	}
	v := describe(item.Path, st)
	if v.Kind == "file" && v.MIME == "" && !dataless(st) {
		if sniffed, e := Inspect(item.Path); e == nil {
			v = sniffed
		}
	}
	if item.Kind == "link" {
		v.Kind = "link"
	}
	return v
}

func list(dir string) ([]Item, error) { return listContext(context.Background(), dir) }

func listContext(ctx context.Context, dir string) ([]Item, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Item
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries, err := f.ReadDir(256)
		if err != nil && err != io.EOF {
			return nil, err
		}
		if len(out)+len(entries) > maxEntries {
			return nil, fmt.Errorf("directory contains more than %d entries", maxEntries)
		}
		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			path := filepath.Join(dir, e.Name())
			st, err := e.Info()
			if err != nil {
				continue
			}
			v := describe(path, st)
			if st.Mode()&os.ModeSymlink != 0 {
				if target, err := os.Stat(path); err == nil {
					v = describe(path, target)
				} else {
					v = Item{Name: e.Name(), Path: path}
				}
				v.Kind = "link"
			}
			out = append(out, v)
		}
		if err == io.EOF {
			break
		}
	}
	slices.SortFunc(out, func(a, b Item) int {
		if a.Kind != b.Kind {
			if a.Kind == "directory" {
				return -1
			}
			if b.Kind == "directory" {
				return 1
			}
		}
		if v := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); v != 0 {
			return v
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out, nil
}
