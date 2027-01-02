// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package devicepolicy

// Policies narrow the set of available transports. They never enable
// transports or change the address the user selected.
import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"golang.org/x/mod/semver"
)

type Decision struct {
	Allowed bool   `json:"allowed"`
	Key     string `json:"key,omitempty"`
	Cause   string `json:"cause,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Store   string `json:"store,omitempty"`
}

type Origins struct {
	Any      bool     `json:"any"`
	Patterns []string `json:"patterns,omitempty"`
	Store    string   `json:"store,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

type Store struct {
	Kind     string `json:"kind"`
	Location string `json:"location,omitempty"`
	State    string `json:"state"`
	Scope    string `json:"scope,omitempty"`
	Error    string `json:"error,omitempty"`
}

type Policy struct {
	Managed        bool     `json:"managed"`
	ManagedBy      string   `json:"managed_by,omitempty"`
	Untrusted      bool     `json:"untrusted,omitempty"`
	Minimum        string   `json:"minimum_version,omitempty"`
	Remote         Decision `json:"remote_access"`
	Tailscale      Decision `json:"tailscale"`
	Anonymous      Decision `json:"anonymous"`
	Pairing        Decision `json:"pairing"`
	NetworkPlugins Decision `json:"network_plugins"`
	Origins        Origins  `json:"websocket_origins"`
}

type Report struct {
	Policy
	Version  string   `json:"rex_version"`
	Stores   []Store  `json:"stores"`
	Warnings []string `json:"warnings"`
}

type source struct {
	store Store
	data  []byte
	err   error
}

func (p *Policy) features() map[string]*Decision {
	return map[string]*Decision{
		"allow_remote_access":   &p.Remote,
		"allow_anonymous":       &p.Anonymous,
		"allow_tailscale":       &p.Tailscale,
		"allow_pairing":         &p.Pairing,
		"allow_network_plugins": &p.NetworkPlugins,
	}
}

func (p *Policy) lockAll(d Decision) {
	for _, feature := range p.features() {
		*feature = d
	}
}

// Unmanaged is the effective policy when no administrator settings exist.
// It does not consult the client machine's policy stores.
func Unmanaged() Policy { return merge("", nil).Policy }

func merge(version string, srcs []source) Report {
	r := Report{Version: version, Warnings: []string{}, Stores: []Store{}}
	r.lockAll(Decision{Allowed: true})
	r.Origins.Any = true
	var failed string
	for _, s := range srcs {
		st := s.store
		if st.State != "absent" {
			r.Managed = true
			err := s.err
			if err == nil {
				err = r.apply(st.Location, s.data)
			}
			if err != nil {
				st.State, st.Error = "invalid", err.Error()
				r.Untrusted = true
				failed = st.Location
			} else {
				st.State = "valid"
			}
		}
		r.Stores = append(r.Stores, st)
	}
	if r.Untrusted {
		r.lockAll(Decision{Cause: "untrusted", Reason: "cannot verify device policy at " + failed, Store: failed})
		r.Origins = Origins{Store: failed, Reason: "device policy is untrusted"}
		return r
	}
	if r.Minimum != "" {
		actual := "v" + strings.TrimPrefix(version, "v")
		if !semver.IsValid(actual) || semver.Compare(actual, "v"+r.Minimum) < 0 || strings.Contains(version, "-dev") {
			r.Remote = Decision{Key: "minimum_version", Cause: "minimum_version", Reason: "device policy requires version " + r.Minimum + " or later"}
		}
	}
	if !r.Remote.Allowed {
		r.lockAll(r.Remote)
	}
	return r
}

func (r *Report) apply(location string, raw []byte) error {
	data, err := cleanJSON(raw)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return fmt.Errorf("expected a JSON object")
	}
	keys := map[string]bool{}
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return err
		}
		name, ok := k.(string)
		if !ok || keys[name] {
			return fmt.Errorf("invalid or duplicate key %q", k)
		}
		keys[name] = true
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return err
		}
		bad := func() error { return fmt.Errorf("invalid value for %q", name) }
		if feature := r.features()[name]; feature != nil {
			var b *bool
			if json.Unmarshal(v, &b) != nil || b == nil {
				return bad()
			}
			if !*b && feature.Allowed {
				*feature = Decision{Cause: "policy", Key: name, Reason: name + " is false in " + location, Store: location}
			}
			continue
		}
		switch name {
		case "version":
			if string(v) != "1" {
				return bad()
			}
		case "managed_by":
			var who *string
			if json.Unmarshal(v, &who) != nil || who == nil {
				return bad()
			}
			if r.ManagedBy == "" {
				r.ManagedBy = *who
			}
		case "minimum_version":
			var min string
			if json.Unmarshal(v, &min) != nil || !semver.IsValid("v"+min) || strings.Count(min, ".") < 2 {
				return bad()
			}
			if r.Minimum == "" || semver.Compare("v"+min, "v"+r.Minimum) > 0 {
				r.Minimum = min
			}
		case "websocket_origins":
			var patterns []*string
			if json.Unmarshal(v, &patterns) != nil || patterns == nil {
				return bad()
			}
			var keep []string
			for _, pattern := range patterns {
				if pattern == nil || *pattern == "" {
					return bad()
				}
				lower := strings.ToLower(*pattern)
				if (r.Origins.Any || slices.Contains(r.Origins.Patterns, lower)) && !slices.Contains(keep, lower) {
					keep = append(keep, lower)
				}
			}
			slices.Sort(keep)
			r.Origins = Origins{Store: location, Patterns: keep}
		default:
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s: unknown policy key %q", location, name))
		}
	}
	if _, err := d.Token(); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("unexpected content after policy")
	}
	if !keys["version"] {
		return fmt.Errorf("version is required")
	}
	return nil
}

// Remove comments without touching quoted text or joining tokens.
// A comma is optional immediately before a closing brace or bracket.
func cleanJSON(src []byte) ([]byte, error) {
	b := bytes.Clone(bytes.TrimPrefix(src, []byte{0xef, 0xbb, 0xbf}))
	quoted := false
	prev := -1
	for i := 0; i < len(b); i++ {
		if quoted {
			if b[i] == '\\' {
				i++
			} else if b[i] == '"' {
				quoted = false
				prev = i
			}
			continue
		}
		switch b[i] {
		case '"':
			quoted = true
		case ' ', '\r', '\n', '\t':
			continue
		case '/':
			if i+1 == len(b) {
				return nil, fmt.Errorf("incomplete comment")
			}
			if b[i+1] == '/' {
				for i < len(b) && b[i] != '\n' && b[i] != '\r' {
					b[i] = ' '
					i++
				}
				continue
			}
			if b[i+1] == '*' {
				end := bytes.Index(b[i+2:], []byte("*/"))
				if end < 0 {
					return nil, fmt.Errorf("unterminated comment")
				}
				last := i + end + 3
				for ; i <= last; i++ {
					b[i] = ' '
				}
				i--
				continue
			}
		case ']', '}':
			if prev >= 0 && b[prev] == ',' {
				b[prev] = ' '
			}
		}
		prev = i
	}
	return b, nil
}
