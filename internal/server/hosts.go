// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	nlua "github.com/bbotella/NemoTerminal/internal/lua"
	"github.com/bbotella/NemoTerminal/pkg/proto"
	"github.com/google/uuid"
)

// The host list (spec/features/019-remote-hosts, HOSTS-*): the hosts init.lua
// declares, and the ones clients stored with hosts.put, kept in hosts.json
// in the state directory exactly as they were sent.

const maxHostsFile = 1 << 20 // HOSTS-PUT-004

// hostNS names declared hosts that have no id of their own (HOSTS-DECL-001).
var hostNS = uuid.MustParse("5d1f3c2e-8b0a-4f6e-9c47-0e9a6f1b2d38")

type hostStore struct {
	mu   sync.Mutex
	hash string // of the list last announced
}

func (s *Server) hosts() *hostStore { return &s.hostStore }

// field is one member of a JSON object, kept in the order it came.
type field struct {
	Key string
	Val json.RawMessage
}

type object []field

func parseObject(raw json.RawMessage) (object, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, fmt.Errorf("not an object")
	}
	var o object
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		k := tok.(string)
		if o.get(k) != nil {
			return nil, fmt.Errorf("jsontext: duplicate object member name %q", k)
		}
		o = append(o, field{k, v})
	}
	return o, nil
}

func (o *object) UnmarshalJSON(b []byte) error {
	p, err := parseObject(b)
	*o = p
	return err
}

func (o object) get(k string) json.RawMessage {
	for _, f := range o {
		if f.Key == k {
			return f.Val
		}
	}
	return nil
}

// set replaces k in place, or appends it.
func (o object) set(k string, v json.RawMessage) object {
	for i, f := range o {
		if f.Key == k {
			o[i].Val = v
			return o
		}
	}
	return append(o, field{k, v})
}

func (o object) del(k string) object {
	for i, f := range o {
		if f.Key == k {
			return append(o[:i:i], o[i+1:]...)
		}
	}
	return o
}

func (o object) str(k string) string {
	var s string
	_ = json.Unmarshal(o.get(k), &s)
	return s
}

func (o object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(f.Key)
		b.Write(k)
		b.WriteByte(':')
		if err := json.Compact(&b, f.Val); err != nil {
			return nil, err
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func rawJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// hostFile is hosts.json (HOSTS-STORE-001).
type hostFile struct {
	Version  int      `json:"version"`
	Entries  []object `json:"entries"`
	Removals []struct {
		ID string `json:"id"`
	} `json:"removals"`
}

func (s *Server) hostsPath() string {
	if s.cfg.StateDir == "" {
		return ""
	}
	return filepath.Join(s.cfg.StateDir, "hosts.json")
}

func (s *Server) readHosts() (*hostFile, *proto.Error) {
	f := &hostFile{Version: 1}
	p := s.hostsPath()
	if p == "" {
		return f, nil
	}
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return f, nil
	}
	if err == nil {
		err = json.Unmarshal(b, f)
	}
	if err != nil {
		return nil, proto.Errorf("conflict", "the host list in %s cannot be read (%v); fix the file or remove it", p, err)
	}
	return f, nil
}

func (s *Server) writeHosts(f *hostFile) *proto.Error {
	var b bytes.Buffer
	b.WriteString("{\n  \"version\": 1,\n  \"entries\": [")
	for i, e := range f.Entries {
		if i > 0 {
			b.WriteByte(',')
		}
		j, _ := e.MarshalJSON()
		b.WriteString("\n    ")
		b.Write(j)
	}
	if len(f.Entries) > 0 {
		b.WriteString("\n  ")
	}
	b.WriteString("],\n  \"removals\": [")
	for i, r := range f.Removals {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "\n    {\"id\":%s}", rawJSON(r.ID))
	}
	if len(f.Removals) > 0 {
		b.WriteString("\n  ")
	}
	b.WriteString("]\n}\n")
	if b.Len() > maxHostsFile {
		return proto.Errorf("too_large", "the host list would take %d bytes, more than its limit of %d", b.Len(), maxHostsFile)
	}
	p := s.hostsPath()
	tmp := p + ".tmp"
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return proto.Errorf("internal", "saving the host list: %v", err)
	}
	if err := os.WriteFile(tmp, b.Bytes(), 0o600); err != nil {
		return proto.Errorf("internal", "saving the host list: %v", err)
	}
	if err := os.Rename(tmp, p); err != nil {
		return proto.Errorf("internal", "saving the host list: %v", err)
	}
	return nil
}

func (f *hostFile) removed(id string) bool {
	for _, r := range f.Removals {
		if r.ID == id {
			return true
		}
	}
	return false
}

// listedHost is a host of the list, with what messages say about it.
type listedHost struct {
	obj      object
	id       string
	label    string
	endpoint string // the first
	source   string // the declaring line, for a declared host
}

// declaredHosts checks the declarations: the good ones, and a warning for
// each that is left out (HOSTS-DECL-001, HOSTS-DECL-002). The warnings come
// in three rounds: wrong members, then wrong labels and endpoints, then
// labels already taken. A declaration whose id was removed takes no label.
func declaredHosts(decls []nlua.HostDecl, removed func(id string) bool) ([]listedHost, []nlua.Diagnostic) {
	var diags []nlua.Diagnostic
	warn := func(d nlua.HostDecl, msg string) {
		diags = append(diags, nlua.Diagnostic{Severity: "warning", Source: d.Source, Message: msg})
	}
	type decl struct {
		nlua.HostDecl
		id string
	}
	var valid []decl
	for _, d := range decls {
		if d.Err != "" {
			warn(d, d.Err)
		}
	}
	for _, d := range decls {
		if d.Err != "" {
			continue
		}
		if msg := checkLabel(d.Label); msg != "" {
			warn(d, fmt.Sprintf("host %q is ignored: host record label: %s", d.Label, msg))
			continue
		}
		if msg := checkEndpoints(d.Endpoints); msg != "" {
			warn(d, fmt.Sprintf("host %q is ignored: host record %s", d.Label, msg))
			continue
		}
		id := d.ID
		if id == "" {
			id = "host:" + uuid.NewSHA1(hostNS, []byte(strings.ToLower(d.Label))).String()
		}
		if removed == nil || !removed(id) {
			valid = append(valid, decl{d, id})
		}
	}
	var out []listedHost
	for _, d := range valid {
		if other := findLabel(out, d.Label, ""); other != nil {
			warn(d.HostDecl, "the label "+rawJSONString(other.label)+" is already used by "+other.describe())
			continue
		}
		o := object{{"id", rawJSON(d.id)}, {"label", rawJSON(d.Label)}, {"endpoints", rawJSON(d.Endpoints)}}
		if d.Icon != "" {
			o = append(o, field{"icon", rawJSON(d.Icon)})
		}
		o = append(o, field{"source", rawJSON(d.Source)})
		out = append(out, listedHost{obj: o, id: d.id, label: d.Label, endpoint: d.Endpoints[0], source: d.Source})
	}
	return out, diags
}

func rawJSONString(s string) string { return string(rawJSON(s)) }

func (h *listedHost) describe() string {
	s := "the host at " + h.endpoint
	if h.source != "" {
		s += " declared at " + h.source
	}
	return s
}

func findLabel(list []listedHost, label, exceptID string) *listedHost {
	for i := range list {
		if list[i].id != exceptID && strings.EqualFold(list[i].label, label) {
			return &list[i]
		}
	}
	return nil
}

// hostList is what hosts.list shows: declared hosts that no stored host
// replaces and none was removed, then the stored ones, by label
// (HOSTS-LIST-001).
func (s *Server) hostList() ([]listedHost, []nlua.Diagnostic, *proto.Error) {
	good, _, _ := s.configState().snapshot()
	var decls []nlua.HostDecl
	if good != nil {
		decls = good.Hosts
	}
	f, perr := s.readHosts()
	if perr != nil {
		return nil, nil, perr
	}
	declared, diags := declaredHosts(decls, f.removed)
	stored := map[string]bool{}
	var list []listedHost
	for _, e := range f.Entries {
		id := e.str("id")
		stored[id] = true
		var eps []string
		_ = json.Unmarshal(e.get("endpoints"), &eps)
		first := ""
		if len(eps) > 0 {
			first = eps[0]
		}
		list = append(list, listedHost{obj: e, id: id, label: e.str("label"), endpoint: first})
	}
	for _, d := range declared {
		if !stored[d.id] {
			list = append(list, d)
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := strings.ToLower(list[i].label), strings.ToLower(list[j].label)
		if a != b {
			return a < b
		}
		return list[i].label < list[j].label
	})
	return list, diags, nil
}

// hostsHash is the SHA-256 of the list's compact JSON (HOSTS-LIST-002).
func hostsHash(list []listedHost) string {
	objs := make([]object, len(list))
	for i, h := range list {
		objs[i] = h.obj
	}
	var b []byte
	if len(objs) == 0 {
		b = []byte("[]")
	} else {
		b, _ = json.Marshal(objs)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s *Server) mHostsList(c *conn, _ json.RawMessage) (any, *proto.Error) {
	hs := s.hosts()
	hs.mu.Lock()
	defer hs.mu.Unlock()
	list, diags, perr := s.hostList()
	if perr != nil {
		return nil, perr
	}
	objs := make([]object, len(list))
	for i, h := range list {
		objs[i] = h.obj
	}
	out := o("hosts", objs, "hash", hostsHash(list))
	if len(diags) > 0 {
		out = append(out, o("diagnostics", diags)...)
	}
	return out, nil
}

// CheckHostID is shared with the Lua side.
var checkHostID = nlua.CheckHostID

func checkLabel(l string) string {
	switch {
	case l == "":
		return "is empty"
	case startsOrEndsSpace(l):
		return rawJSONString(l) + " has leading or trailing space"
	case utf8.RuneCountInString(l) > 64:
		return "is longer than 64 characters"
	}
	return ""
}

func startsOrEndsSpace(s string) bool {
	first, _ := utf8.DecodeRuneInString(s)
	last, _ := utf8.DecodeLastRuneInString(s)
	return unicode.IsSpace(first) || unicode.IsSpace(last)
}

func checkEndpoints(eps []string) string {
	if len(eps) == 0 {
		return "endpoints: is empty, but a host needs at least one endpoint"
	}
	for i, e := range eps {
		if msg := checkEndpoint(e); msg != "" {
			return fmt.Sprintf("endpoints[%d]: %s", i, msg)
		}
	}
	return ""
}

// checkEndpoint takes what -S takes (HOSTS-PUT-002).
func checkEndpoint(e string) string {
	if e == "" {
		return "server endpoint is empty"
	}
	scheme, _, ok := strings.Cut(e, "://")
	if !ok {
		return "" // a socket path, or a label
	}
	u, err := url.Parse(e)
	if err != nil {
		return fmt.Sprintf("server endpoint %q: %v", e, err)
	}
	q := e
	switch strings.ToLower(scheme) {
	case "unix":
		if u.User != nil {
			return fmt.Sprintf("server endpoint %q must not include user information", q)
		}
		if u.Host != "" {
			return fmt.Sprintf("Unix server endpoint %q must not include a host", q)
		}
		if !strings.HasPrefix(u.Path, "/") {
			return fmt.Sprintf("Unix server endpoint %q must contain an absolute path", q)
		}
	case "ssh":
		if u.Hostname() == "" {
			return fmt.Sprintf("ssh endpoint %q must include a host", q)
		}
		if _, has := u.User.Password(); has {
			return fmt.Sprintf("ssh endpoint %q must not include a password; ssh asks for one itself, or uses a key", q)
		}
		if p := u.Port(); p != "" {
			if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
				return fmt.Sprintf("ssh endpoint %q has an invalid port %q", q, p)
			}
		}
	case "http", "https":
		if u.Hostname() == "" {
			return fmt.Sprintf("server endpoint %q must include a host", q)
		}
		if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return fmt.Sprintf("server endpoint %q must not include a query or fragment", q)
		}
	case "npipe":
		if u.Host != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Sprintf("named pipe endpoint %q must not include a host, user information, a query, or a fragment", q)
		}
	case "tailnet", "tailnet-serve", "login-server":
		return fmt.Sprintf("%q is a listen-only endpoint; a client cannot connect to it", q)
	default:
		// A transport can be installed after a host has been registered.
		// Endpoint validation does not try to launch or resolve the plugin.
		if scheme == "" {
			return "server endpoint scheme is empty"
		}
	}
	return ""
}

func (s *Server) mHostsPut(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var in struct {
		Host json.RawMessage `json:"host"`
	}
	if perr := decode(payload, &in); perr != nil {
		return nil, perr
	}
	if len(in.Host) == 0 || string(in.Host) == "null" {
		return nil, proto.Errorf("bad_request", "host record host: jsontext: unexpected EOF")
	}
	if k := rawKind(in.Host); k != "object" {
		return nil, proto.Errorf("bad_request", "host record host: json: cannot unmarshal JSON %s into Go apitypes.HostRecord", k)
	}
	h, err := parseObject(in.Host)
	if err != nil {
		return nil, proto.Errorf("bad_request", "host record host: %v", err)
	}
	if msg := checkMembers(h); msg != "" {
		return nil, proto.Errorf("bad_request", "host record host: %s", msg)
	}
	label, eps := h.str("label"), []string(nil)
	_ = json.Unmarshal(h.get("endpoints"), &eps)
	if msg := checkLabel(label); msg != "" {
		return nil, proto.Errorf("bad_request", "host record label: %s", msg)
	}
	if msg := checkEndpoints(eps); msg != "" {
		return nil, proto.Errorf("bad_request", "host record %s", msg)
	}
	if s.hostsPath() == "" {
		return nil, proto.Errorf("not_supported", "this server has no state directory, so it cannot store hosts")
	}
	hs := s.hosts()
	hs.mu.Lock()
	defer hs.mu.Unlock()
	list, _, perr := s.hostList()
	if perr != nil {
		return nil, perr
	}
	id := h.str("id")
	if other := findLabel(list, label, id); other != nil {
		return nil, proto.Errorf("conflict", "the label %s is already used by %s", rawJSONString(other.label), other.describe())
	}
	f, perr := s.readHosts()
	if perr != nil {
		return nil, perr
	}
	h = h.del("source")
	at := -1
	for i, e := range f.Entries {
		if id != "" && e.str("id") == id {
			at = i
		}
	}
	if at >= 0 && sameHost(f.Entries[at], h) {
		// Nothing changes (HOSTS-PUT-003).
		return o("host", f.Entries[at], "hash", hostsHash(list)), nil
	}
	if id == "" {
		h = h.set("id", rawJSON("host:"+uuid.Must(uuid.NewV7()).String()))
		id = h.str("id")
	}
	h = h.set("updated_at", rawJSON(time.Now().UTC().Format(time.RFC3339Nano)))
	if at >= 0 {
		f.Entries[at] = h
	} else {
		f.Entries = append(f.Entries, h)
	}
	kept := f.Removals[:0]
	for _, r := range f.Removals {
		if r.ID != id {
			kept = append(kept, r)
		}
	}
	f.Removals = kept
	if perr := s.writeHosts(f); perr != nil {
		return nil, perr
	}
	hash := s.announceHosts(hs)
	return o("host", h, "hash", hash), nil
}

// rawKind names a JSON value's type as Go's decoder does.
func rawKind(raw json.RawMessage) string {
	switch t := bytes.TrimSpace(raw); {
	case len(t) == 0:
		return "null"
	case t[0] == '{':
		return "object"
	case t[0] == '[':
		return "array"
	case t[0] == '"':
		return "string"
	case t[0] == 't' || t[0] == 'f':
		return "boolean"
	case t[0] == 'n':
		return "null"
	}
	return "number"
}

// checkMembers checks the types of the members nemo reads, in the order
// they came, with the decoder's words (HOSTS-PUT-002).
func checkMembers(h object) string {
	bad := func(raw json.RawMessage, goType, path string) string {
		return fmt.Sprintf("json: cannot unmarshal JSON %s into Go %s within %q", rawKind(raw), goType, path)
	}
	for _, f := range h {
		k := rawKind(f.Val)
		if k == "null" {
			continue
		}
		switch f.Key {
		case "id":
			if k != "string" {
				return bad(f.Val, "apitypes.HostRecordID", "/id") + fmt.Sprintf(": json: cannot unmarshal %s into Go value of type string", k)
			}
			var id string
			_ = json.Unmarshal(f.Val, &id)
			if err := checkHostID(id); err != nil {
				return fmt.Sprintf(`json: cannot unmarshal JSON string into Go apitypes.HostRecordID within "/id": %v`, err)
			}
		case "label", "icon", "host_id", "added_from":
			if k != "string" {
				return bad(f.Val, "string", "/"+f.Key)
			}
		case "updated_at":
			if k != "string" {
				return bad(f.Val, "time.Time", "/updated_at")
			}
			var ts string
			_ = json.Unmarshal(f.Val, &ts)
			if _, err := time.Parse(time.RFC3339, ts); err != nil {
				return bad(f.Val, "time.Time", "/updated_at") + ": " + err.Error()
			}
		case "endpoints":
			if k != "array" {
				return bad(f.Val, "[]string", "/endpoints")
			}
			var items []json.RawMessage
			_ = json.Unmarshal(f.Val, &items)
			for i, it := range items {
				if rawKind(it) != "string" {
					return bad(it, "string", fmt.Sprintf("/endpoints/%d", i))
				}
			}
		}
	}
	return ""
}

// sameHost compares two hosts but for updated_at.
func sameHost(a, b object) bool {
	x, _ := a.del("updated_at").MarshalJSON()
	y, _ := append(object(nil), b...).del("updated_at").MarshalJSON()
	return bytes.Equal(x, y)
}

func (s *Server) mHostsRemove(c *conn, payload json.RawMessage) (any, *proto.Error) {
	var in struct {
		ID *string `json:"id"`
	}
	if err := json.Unmarshal(payload, &in); err != nil && len(payload) > 0 {
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) {
			return nil, proto.Errorf("bad_request", `netapi: decoding args for "hosts.remove": json: cannot unmarshal %s into Go value of type string`, te.Value)
		}
		return nil, proto.Errorf("bad_request", `netapi: decoding args for "hosts.remove": %v`, err)
	}
	if in.ID != nil {
		if err := checkHostID(*in.ID); err != nil {
			return nil, proto.Errorf("bad_request", `netapi: decoding args for "hosts.remove": %v`, err)
		}
	}
	hs := s.hosts()
	hs.mu.Lock()
	defer hs.mu.Unlock()
	list, _, perr := s.hostList()
	if perr != nil {
		return nil, perr
	}
	listed := in.ID != nil && slicesIndex(list, *in.ID) >= 0
	if !listed {
		return o("removed", false, "hash", hostsHash(list)), nil
	}
	if s.hostsPath() == "" {
		return nil, proto.Errorf("not_supported", "this server has no state directory, so it cannot change its hosts")
	}
	f, perr := s.readHosts()
	if perr != nil {
		return nil, perr
	}
	id := *in.ID
	kept := f.Entries[:0]
	for _, e := range f.Entries {
		if e.str("id") != id {
			kept = append(kept, e)
		}
	}
	f.Entries = kept
	good, _, _ := s.configState().snapshot()
	if good != nil {
		declared, _ := declaredHosts(good.Hosts, nil)
		if slicesIndex(declared, id) >= 0 && !f.removed(id) {
			f.Removals = append(f.Removals, struct {
				ID string `json:"id"`
			}{id})
		}
	}
	if perr := s.writeHosts(f); perr != nil {
		return nil, perr
	}
	if s.mesh != nil && localClient(c) {
		var endpoints []string
		_ = json.Unmarshal(list[slicesIndex(list, id)].obj.get("endpoints"), &endpoints)
		for _, endpoint := range endpoints {
			if !strings.HasPrefix(endpoint, "pair://") {
				continue
			}
			used := false
			for _, other := range list {
				if other.id != id {
					var eps []string
					_ = json.Unmarshal(other.obj.get("endpoints"), &eps)
					for _, ep := range eps {
						if ep == endpoint {
							used = true
						}
					}
				}
			}
			if !used && s.mesh.PairedHere(endpoint) && s.mesh.Forget(endpoint) != nil {
				return nil, proto.Errorf("internal", "cannot remove pairing state")
			}
		}
	}
	return o("removed", true, "hash", s.announceHosts(hs)), nil
}

func slicesIndex(list []listedHost, id string) int {
	for i, h := range list {
		if h.id == id {
			return i
		}
	}
	return -1
}

// announceHosts sends hosts_changed to every client when the list's hash
// moved since the last announcement (HOSTS-EVENT-001). Called with hs.mu.
func (s *Server) announceHosts(hs *hostStore) string {
	list, _, perr := s.hostList()
	if perr != nil {
		return hs.hash
	}
	hash := hostsHash(list)
	if hash == hs.hash {
		return hash
	}
	hs.hash = hash
	s.mu.Lock()
	for c := range s.conns {
		c.sendEvent(o("type", "hosts_changed", "payload", o("hash", hash)))
	}
	s.mu.Unlock()
	return hash
}

// hostsConfigChanged announces a change the config made to the list.
func (s *Server) hostsConfigChanged() {
	hs := s.hosts()
	hs.mu.Lock()
	defer hs.mu.Unlock()
	s.announceHosts(hs)
}

// initHosts records the starting hash, so that the first change is
// announced and the starting list is not.
func (s *Server) initHosts() {
	hs := s.hosts()
	hs.mu.Lock()
	defer hs.mu.Unlock()
	if list, _, perr := s.hostList(); perr == nil {
		hs.hash = hostsHash(list)
	}
}
