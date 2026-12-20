// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/clientcore"
	"github.com/spf13/cobra"
)

// Limits on what plugin install fetches.
const (
	pluginMaxDownload = 64 << 20 // a tarball, as downloaded
	pluginMaxUnpacked = 64 << 20 // its files, unpacked
	pluginMaxFiles    = 10000
)

// pluginFetchTimeout bounds one fetch: a clone or a download.
var pluginFetchTimeout = 5 * time.Minute

// pluginDirs are the plugins directories: the server's, next to init.lua,
// and the client's, next to client.lua. They are often the same.
type pluginDirs struct {
	server, client string
	only           string // --dir: this one alone
}

func (g *globals) pluginDirs(only string) pluginDirs {
	return pluginDirs{
		server: filepath.Join(filepath.Dir(defaultConfigPath()), "plugins"),
		client: filepath.Join(filepath.Dir(clientConfigPath()), "plugins"),
		only:   only,
	}
}

// all is every plugins directory, each once.
func (d pluginDirs) all() []string {
	if d.only != "" {
		return []string{d.only}
	}
	if d.server == d.client {
		return []string{d.server}
	}
	return []string{d.server, d.client}
}

// forKind is where a plugin of the manifest's kind goes: the server's
// directory for a server part, the client's for a client part.
func (d pluginDirs) forKind(m clientcore.PluginManifest) []string {
	if d.only != "" {
		return []string{d.only}
	}
	var out []string
	if m.Server() {
		out = append(out, d.server)
	}
	if m.Client() && (len(out) == 0 || d.client != d.server) {
		out = append(out, d.client)
	}
	return out
}

// hint says what loads a plugin of the manifest's kind again.
func hint(w io.Writer, m clientcore.PluginManifest) {
	if m.Server() {
		fmt.Fprintln(w, "The server loads server plugins on nemo config reload, or when it starts.")
	}
	if m.Client() {
		fmt.Fprintln(w, "nemo attach loads client plugins when it starts, or on ui.reload_config.")
	}
}

// installedKind is the manifest of plugin name in the first of dirs that
// has a readable one.
func installedKind(dirs []string, name string) clientcore.PluginManifest {
	for _, dir := range dirs {
		if m, err := clientcore.ReadPluginManifest(filepath.Join(dir, name)); err == nil {
			return m
		}
	}
	return clientcore.PluginManifest{}
}

func newPluginCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "plugin",
		Short: "Install and look after plugins",
		Long: `Install, list, update, remove, turn on and turn off plugins (see docs/plugins.md).

Server plugins live in plugins/ beside the server's init.lua, client plugins
in plugins/ beside client.lua; a plugin of kind "both" goes to each. Each
directory's plugins.lock records where its plugins came from and the exact
commit or checksum installed.`,
	}
	var dir string
	cmd.PersistentFlags().StringVar(&dir, "dir", "", "work on the plugins directory `DIR` alone")
	dirs := func() pluginDirs { return g.pluginDirs(dir) }
	cmd.AddCommand(newPluginInstallCmd(g, dirs), newPluginLsCmd(g, dirs), newPluginUpdateCmd(g, dirs),
		newPluginRemoveCmd(g, dirs), newPluginEnableCmd(g, dirs, true), newPluginEnableCmd(g, dirs, false))
	return cmd
}

// ---- fetching -------------------------------------------------------------

// fetched is a plugin as fetched from its source, in a scratch directory.
type fetched struct {
	root     string // the directory holding plugin.json
	manifest clientcore.PluginManifest
	source   string
	ref      string
	commit   string // git
	sha256   string // tarball
	cleanup  func()
}

// pin is what the lock file records of where it came from.
func (f *fetched) pin() string {
	if f.commit != "" {
		return "commit " + f.commit
	}
	return "sha256 " + f.sha256
}

// splitSource takes an @REF off a git source: the part after the last @,
// unless that is part of the host (git@host:path).
func splitSource(s string) (string, string) {
	i := strings.LastIndex(s, "@")
	if i <= 0 || strings.ContainsAny(s[i+1:], ":/") || s[i+1:] == "" {
		return s, ""
	}
	return s[:i], s[i+1:]
}

// isTarball: an http(s) URL of a .tar, .tar.gz or .tgz file.
func isTarball(s string) bool {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	p := strings.ToLower(u.Path)
	return strings.HasSuffix(p, ".tar.gz") || strings.HasSuffix(p, ".tgz") || strings.HasSuffix(p, ".tar")
}

// sourceScheme finds a source's scheme as git does, by its text: NAME://
// for a URL, NAME:: for a remote helper. Go's URL parser is not asked, as
// git takes URLs it refuses.
var sourceScheme = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*)(://|::)`)

// checkTransport takes sources over transports that authenticate the
// far end (https, ssh), local ones, and scp-style user@host:path. Others
// (http, git, ftp, …), which anyone on the network path could tamper
// with, only to this machine or when insecure says to accept that.
func checkTransport(source string, insecure bool) error {
	m := sourceScheme.FindStringSubmatch(source)
	if m == nil || insecure {
		return nil // a path, or user@host:path
	}
	scheme := strings.ToLower(m[1])
	if m[2] == "::" {
		return fmt.Errorf("%s names a git remote helper (%s::): give a URL", source, scheme)
	}
	switch scheme {
	case "https", "ssh", "git+ssh", "ssh+git", "file":
		return nil
	case "http", "git":
		// Only to this machine, and only a URL that parses: what does not
		// cannot be shown to stay here.
		if u, err := url.Parse(source); err == nil {
			h := u.Hostname()
			if ip := net.ParseIP(h); h == "localhost" || (ip != nil && ip.IsLoopback()) {
				return nil
			}
		}
	}
	return fmt.Errorf("%s is fetched over %s://, which anyone on the network path could change: use https or ssh, or --insecure to take that risk",
		source, scheme)
}

// fetchPlugin fetches source at ref into a scratch directory and reads
// its manifest.
func fetchPlugin(ctx context.Context, source, ref string, insecure bool) (*fetched, error) {
	if err := checkTransport(source, insecure); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "nemo-plugin-")
	if err != nil {
		return nil, err
	}
	f := &fetched{source: source, ref: ref, cleanup: func() { os.RemoveAll(tmp) }}
	ctx, cancel := context.WithTimeout(ctx, pluginFetchTimeout)
	defer cancel()
	src := filepath.Join(tmp, "src")
	if isTarball(source) {
		if ref != "" {
			err = errors.New("a tarball has no tag or commit to ask for")
		} else {
			f.sha256, err = fetchTarball(ctx, source, src, insecure)
		}
	} else {
		f.commit, err = fetchGit(ctx, source, ref, src)
	}
	if err == nil {
		f.root, err = pluginRoot(src)
	}
	if err == nil {
		f.manifest, err = readFetchedManifest(f.root)
	}
	if err != nil {
		f.cleanup()
		return nil, err
	}
	return f, nil
}

// git runs git with no prompts and no configuration of the user's that
// could run programs.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
		// Transports that run commands named in the URL.
		"-c", "protocol.ext.allow=never", "-c", "protocol.fd.allow=never"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "GIT_CONFIG_NOSYSTEM=1")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return strings.TrimSpace(out.String()), nil
}

func fetchGit(ctx context.Context, source, ref, dst string) (string, error) {
	if strings.HasPrefix(source, "-") {
		return "", fmt.Errorf("%q is not a git URL", source)
	}
	if _, err := git(ctx, "", "clone", "--quiet", "--no-checkout", "--", source, dst); err != nil {
		return "", err
	}
	target := "HEAD"
	if ref != "" {
		if strings.HasPrefix(ref, "-") {
			return "", fmt.Errorf("%q is not a tag, branch or commit", ref)
		}
		target = ref
		// A branch is the remote's: the clone has it as origin/BRANCH.
		if _, err := git(ctx, dst, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+ref); err == nil {
			target = "origin/" + ref
		}
	}
	commit, err := git(ctx, dst, "rev-parse", "--verify", target+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("%s has no tag, branch or commit %q", source, ref)
	}
	if _, err := git(ctx, dst, "checkout", "--quiet", "--detach", commit); err != nil {
		return "", err
	}
	return commit, nil
}

func fetchTarball(ctx context.Context, source, dst string, insecure bool) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		// No redirect from https to plain http.
		return checkTransport(r.URL.String(), insecure)
	}}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", source, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, pluginMaxDownload+1))
	if err != nil {
		return "", err
	}
	if len(body) > pluginMaxDownload {
		return "", fmt.Errorf("%s is larger than %d MiB", source, pluginMaxDownload>>20)
	}
	sum := sha256.Sum256(body)
	if err := untar(body, dst); err != nil {
		return "", fmt.Errorf("%s: %v", source, err)
	}
	return hex.EncodeToString(sum[:]), nil
}

// untar unpacks a tarball, gzipped or not, into dst. It takes only files
// and directories, each inside dst.
func untar(body []byte, dst string) error {
	var r io.Reader = bytes.NewReader(body)
	if len(body) > 2 && body[0] == 0x1f && body[1] == 0x8b {
		gz, err := gzip.NewReader(r)
		if err != nil {
			return err
		}
		r = gz
	}
	tr := tar.NewReader(r)
	var total int64
	for n := 0; ; n++ {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if n >= pluginMaxFiles {
			return fmt.Errorf("more than %d entries", pluginMaxFiles)
		}
		name := path.Clean(strings.TrimPrefix(h.Name, "./"))
		if name == "." {
			continue
		}
		if path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") || strings.Contains(name, "\\") {
			return fmt.Errorf("%q is outside the plugin", h.Name)
		}
		p := filepath.Join(dst, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if total += h.Size; total > pluginMaxUnpacked {
				return fmt.Errorf("larger than %d MiB unpacked", pluginMaxUnpacked>>20)
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if h.Mode&0o111 != 0 {
				mode = 0o755
			}
			out, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, io.LimitReader(tr, h.Size))
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("%q is not a file or a directory: plugins hold only those", h.Name)
		}
	}
}

// pluginRoot is the directory with plugin.json: src, or the one directory
// in it (a tarball made of a directory).
func pluginRoot(src string) (string, error) {
	if _, err := os.Lstat(filepath.Join(src, clientcore.PluginManifestFile)); err == nil {
		return src, nil
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return "", err
	}
	if len(entries) == 1 && entries[0].IsDir() {
		sub := filepath.Join(src, entries[0].Name())
		if _, err := os.Lstat(filepath.Join(sub, clientcore.PluginManifestFile)); err == nil {
			return sub, nil
		}
	}
	return "", fmt.Errorf("no %s: not a nemo plugin", clientcore.PluginManifestFile)
}

func readFetchedManifest(root string) (clientcore.PluginManifest, error) {
	b, err := os.ReadFile(filepath.Join(root, clientcore.PluginManifestFile))
	if err != nil {
		return clientcore.PluginManifest{}, err
	}
	m, err := clientcore.ParsePluginManifest(b)
	if err != nil {
		return m, err
	}
	if m.API > clientcore.PluginAPI {
		return m, fmt.Errorf("%s needs plugin API %d, and this nemo has %d: update nemo", m.Name, m.API, clientcore.PluginAPI)
	}
	for _, part := range []struct {
		want bool
		file string
	}{{m.Server(), clientcore.PluginServerFile}, {m.Client(), clientcore.PluginClientFile}} {
		if _, err := os.Stat(filepath.Join(root, part.file)); part.want && err != nil {
			return m, fmt.Errorf("%s is of kind %s and has no %s", m.Name, m.Kind, part.file)
		}
	}
	return m, nil
}

// ---- installing -----------------------------------------------------------

// place copies the fetched plugin into dir/NAME, replacing what is there,
// and pins it in dir's lock file. It keeps an entry's Disabled.
func place(f *fetched, dir string) error {
	name := f.manifest.Name
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(dir, ".install-"+name+"-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := copyPlugin(f.root, stage); err != nil {
		return err
	}
	tree, err := clientcore.PluginTreeHash(stage)
	if err != nil {
		return err
	}
	if err := os.Chmod(stage, 0o755); err != nil {
		return err
	}
	lock, err := clientcore.ReadPluginLock(dir)
	if err != nil {
		return err
	}
	dst := filepath.Join(dir, name)
	old := ""
	if _, err := os.Lstat(dst); err == nil {
		old = stage + ".old"
		if err := os.Rename(dst, old); err != nil {
			return err
		}
	}
	if err := os.Rename(stage, dst); err != nil {
		if old != "" {
			os.Rename(old, dst)
		}
		return err
	}
	if old != "" {
		os.RemoveAll(old)
	}
	e := &clientcore.LockEntry{Source: f.source, Ref: f.ref, Commit: f.commit, SHA256: f.sha256, Tree: tree, Version: f.manifest.Version}
	if prev := lock.Plugins[name]; prev != nil {
		e.Disabled = prev.Disabled
	}
	lock.Plugins[name] = e
	return clientcore.WritePluginLock(dir, lock)
}

// copyPlugin copies the plugin's files, leaving out .git.
func copyPlugin(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel == "." {
			return nil
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		t := filepath.Join(dst, rel)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			return fmt.Errorf("%s is a symbolic link: plugins may not hold them", rel)
		case d.IsDir():
			return os.MkdirAll(t, 0o755)
		case !d.Type().IsRegular():
			return fmt.Errorf("%s is not a file or a directory", rel)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if info.Mode()&0o111 != 0 {
			mode = 0o755
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(t, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		return err
	})
}

// ask shows question and reads y or yes; yes skips it.
func ask(cmd *cobra.Command, g *globals, yes bool, question string) bool {
	if yes {
		return true
	}
	fmt.Fprint(g.stderr, question+" [y/N] ")
	ans, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	a := strings.ToLower(strings.TrimSpace(ans))
	return a == "y" || a == "yes"
}

func describePlugin(w io.Writer, f *fetched, dirs []string) {
	m := f.manifest
	fmt.Fprintf(w, "%s %s (%s plugin)\n", m.Name, m.Version, m.Kind)
	if m.Description != "" {
		fmt.Fprintf(w, "  %s\n", oneLine(m.Description))
	}
	if m.Homepage != "" {
		fmt.Fprintf(w, "  homepage: %s\n", oneLine(m.Homepage))
	}
	fmt.Fprintf(w, "  from: %s\n  pin: %s\n", f.source, f.pin())
	for _, d := range dirs {
		fmt.Fprintf(w, "  into: %s\n", filepath.Join(d, m.Name))
	}
}

// oneLine keeps a manifest's text from moving the cursor or clearing the
// screen.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return ' '
		}
		return r
	}, s)
}

func newPluginInstallCmd(g *globals, dirs func() pluginDirs) *cobra.Command {
	var yes, force, insecure bool
	var ref string
	c := &cobra.Command{
		Use:   "install SOURCE",
		Short: "Install a plugin from a git repository or a tarball",
		Long: `Fetch a plugin, show its manifest, and install it once you agree.

SOURCE is a git repository (any URL or path git clones, with @REF or --ref
for a tag, branch or commit) or the http(s) URL of a .tar, .tar.gz or .tgz
file. The exact commit, or the tarball's sha256, goes in plugins.lock with
a checksum of the installed files; files that stop matching it are refused
until nemo plugin update. Only plain files and directories are taken.
Sources over plain http:// or git:// are refused unless they are on this
machine or --insecure is given.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			source, r := splitSource(args[0])
			if isTarball(args[0]) {
				source, r = args[0], ""
			}
			if ref != "" {
				r = ref
			}
			f, err := fetchPlugin(cmd.Context(), source, r, insecure)
			if err != nil {
				return err
			}
			defer f.cleanup()
			d := dirs()
			targets := d.forKind(f.manifest)
			for _, t := range targets {
				if _, err := os.Lstat(filepath.Join(t, f.manifest.Name)); err == nil && !force {
					return fmt.Errorf("%s is already in %s: nemo plugin update %s fetches it again, --force replaces it",
						f.manifest.Name, t, f.manifest.Name)
				}
			}
			describePlugin(g.stdout, f, targets)
			if !ask(cmd, g, yes, "Install it?") {
				return exitErr(1, errors.New("stopped; nothing was installed"))
			}
			for _, t := range targets {
				if err := place(f, t); err != nil {
					return err
				}
			}
			fmt.Fprintf(g.stdout, "installed %s %s\n", f.manifest.Name, f.manifest.Version)
			hint(g.stdout, f.manifest)
			return nil
		},
	}
	c.Flags().BoolVarP(&yes, "yes", "y", false, "install without asking")
	c.Flags().BoolVar(&force, "force", false, "replace a plugin of the same name")
	c.Flags().StringVar(&ref, "ref", "", "the tag, branch or commit `REF` of a git source")
	c.Flags().BoolVar(&insecure, "insecure", false, "accept a source over plain http:// or git://")
	return c
}

// ---- looking after them ---------------------------------------------------

type pluginRow struct {
	Name     string `json:"name"`
	Version  string `json:"version,omitempty"`
	Kind     string `json:"kind,omitempty"`
	State    string `json:"state"`
	Error    string `json:"error,omitempty"`
	Dir      string `json:"dir"`
	Source   string `json:"source,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Commit   string `json:"commit,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

func listPlugins(d pluginDirs) ([]pluginRow, error) {
	var rows []pluginRow
	for _, dir := range d.all() {
		found, _, err := clientcore.DiscoverPlugins(dir)
		if err != nil {
			return nil, err
		}
		for _, f := range found {
			r := pluginRow{Name: f.Name(), Version: f.Manifest.Version, Kind: f.Manifest.Kind, State: "on", Dir: f.Dir}
			if f.Lock != nil {
				r.Source, r.Ref, r.Commit, r.SHA256, r.Disabled = f.Lock.Source, f.Lock.Ref, f.Lock.Commit, f.Lock.SHA256, f.Lock.Disabled
			}
			switch {
			case f.Err != nil:
				r.State, r.Error = "broken", f.Err.Error()
			case f.Disabled():
				r.State = "disabled"
			}
			rows = append(rows, r)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return rows, nil
}

func newPluginLsCmd(g *globals, dirs func() pluginDirs) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List the installed plugins",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			rows, err := listPlugins(dirs())
			if err != nil {
				return err
			}
			if asJSON {
				if rows == nil {
					rows = []pluginRow{}
				}
				return printJSON(g.stdout, rows)
			}
			if len(rows) == 0 {
				fmt.Fprintln(g.stdout, "no plugins")
				return nil
			}
			tw := tabwriter.NewWriter(g.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tVERSION\tKIND\tSTATE\tSOURCE\tDIR")
			for _, r := range rows {
				src := r.Source
				switch {
				case src == "":
					src = "(by hand)"
				case r.Ref != "":
					src += "@" + r.Ref
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, oneLine(r.Version), r.Kind, r.State, src, r.Dir)
			}
			tw.Flush()
			for _, r := range rows {
				if r.Error != "" {
					fmt.Fprintf(g.stdout, "%s: %s\n", r.Name, r.Error)
				}
			}
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return c
}

// installed finds NAME in the plugins directories.
func installed(d pluginDirs, name string) ([]string, error) {
	if err := clientcore.PluginNameError(name); err != nil {
		return nil, err
	}
	var out []string
	for _, dir := range d.all() {
		if fi, err := os.Lstat(filepath.Join(dir, name)); err == nil && fi.IsDir() {
			out = append(out, dir)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no plugin %s in %s", name, strings.Join(d.all(), " or "))
	}
	return out, nil
}

func newPluginUpdateCmd(g *globals, dirs func() pluginDirs) *cobra.Command {
	var yes, insecure bool
	c := &cobra.Command{
		Use:   "update [NAME]",
		Short: "Fetch installed plugins again from their sources",
		Long: `Fetch each installed plugin (or NAME alone) again from the source it came
from: a branch, or no ref, moves to its newest commit; a tag or a commit
stays where it is; a tarball is downloaded again. A plugin whose files no
longer match its pin is put back. Asks before replacing any.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d := dirs()
			type job struct {
				dir, name string
				e         *clientcore.LockEntry
			}
			var jobs []job
			for _, dir := range d.all() {
				lock, err := clientcore.ReadPluginLock(dir)
				if err != nil {
					return err
				}
				for name, e := range lock.Plugins {
					if len(args) == 1 && name != args[0] {
						continue
					}
					jobs = append(jobs, job{dir, name, e})
				}
			}
			sort.Slice(jobs, func(i, j int) bool { return jobs[i].name+jobs[i].dir < jobs[j].name+jobs[j].dir })
			if len(args) == 1 && len(jobs) == 0 {
				if _, err := installed(d, args[0]); err != nil {
					return err
				}
			}
			failed := false
			for _, j := range jobs {
				if j.e.Source == "" {
					if len(args) == 1 {
						fmt.Fprintf(g.stdout, "%s was placed by hand: it has no source to fetch\n", j.name)
					}
					continue
				}
				if err := updatePlugin(cmd, g, d, j.dir, j.name, j.e, yes, insecure); err != nil {
					fmt.Fprintf(g.stderr, "%s: %v\n", j.name, err)
					failed = true
				}
			}
			if failed {
				return exitErr(1, errors.New("some plugins were not updated"))
			}
			return nil
		},
	}
	c.Flags().BoolVarP(&yes, "yes", "y", false, "update without asking")
	c.Flags().BoolVar(&insecure, "insecure", false, "accept sources over plain http:// or git://")
	return c
}

func updatePlugin(cmd *cobra.Command, g *globals, d pluginDirs, dir, name string, e *clientcore.LockEntry, yes, insecure bool) error {
	f, err := fetchPlugin(cmd.Context(), e.Source, e.Ref, insecure)
	if err != nil {
		return err
	}
	defer f.cleanup()
	if f.manifest.Name != name {
		return fmt.Errorf("%s now holds a plugin named %s", e.Source, f.manifest.Name)
	}
	same := f.commit == e.Commit && f.sha256 == e.SHA256
	if same {
		tree, err := clientcore.PluginTreeHash(filepath.Join(dir, name))
		if err == nil && tree == e.Tree {
			fmt.Fprintf(g.stdout, "%s %s is up to date\n", name, e.Version)
			return nil
		}
		fmt.Fprintf(g.stdout, "%s: its files changed since it was installed; putting them back\n", name)
	} else {
		fmt.Fprintf(g.stdout, "%s %s → %s\n", name, oneLine(e.Version), oneLine(f.manifest.Version))
	}
	describePlugin(g.stdout, f, []string{dir})
	if !ask(cmd, g, yes, "Update it?") {
		fmt.Fprintf(g.stdout, "%s kept as it was\n", name)
		return nil
	}
	if err := place(f, dir); err != nil {
		return err
	}
	fmt.Fprintf(g.stdout, "updated %s to %s\n", name, f.manifest.Version)
	hint(g.stdout, f.manifest)
	return nil
}

func newPluginRemoveCmd(g *globals, dirs func() pluginDirs) *cobra.Command {
	var yes bool
	c := &cobra.Command{
		Use:     "remove NAME",
		Aliases: []string{"rm"},
		Short:   "Delete an installed plugin",
		Long: `Delete the plugin's directory, in each plugins directory that has it, and
its plugins.lock entry. What a server plugin stored stays in the server's
state directory.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d := dirs()
			name := args[0]
			where, err := installed(d, name)
			if err != nil {
				return err
			}
			for _, dir := range where {
				fmt.Fprintf(g.stdout, "  %s\n", filepath.Join(dir, name))
			}
			m := installedKind(where, name)
			if !ask(cmd, g, yes, "Delete "+name+"?") {
				return exitErr(1, errors.New("stopped; nothing was deleted"))
			}
			for _, dir := range where {
				lock, err := clientcore.ReadPluginLock(dir)
				if err != nil {
					return err
				}
				if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
					return err
				}
				delete(lock.Plugins, name)
				if err := clientcore.WritePluginLock(dir, lock); err != nil {
					return err
				}
			}
			fmt.Fprintf(g.stdout, "removed %s\n", name)
			hint(g.stdout, m)
			return nil
		},
	}
	c.Flags().BoolVarP(&yes, "yes", "y", false, "delete without asking")
	return c
}

func newPluginEnableCmd(g *globals, dirs func() pluginDirs, on bool) *cobra.Command {
	use, short := "enable NAME", "Turn a plugin on"
	if !on {
		use, short = "disable NAME", "Turn a plugin off, keeping it installed"
	}
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d := dirs()
			name := args[0]
			where, err := installed(d, name)
			if err != nil {
				return err
			}
			for _, dir := range where {
				lock, err := clientcore.ReadPluginLock(dir)
				if err != nil {
					return err
				}
				e := lock.Plugins[name]
				if e == nil {
					e = &clientcore.LockEntry{}
					lock.Plugins[name] = e
				}
				e.Disabled = !on
				if err := clientcore.WritePluginLock(dir, lock); err != nil {
					return err
				}
			}
			state := "on"
			if !on {
				state = "off"
			}
			fmt.Fprintf(g.stdout, "%s is %s\n", name, state)
			hint(g.stdout, installedKind(where, name))
			return nil
		},
	}
}
