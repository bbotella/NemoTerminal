// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// Kind is the kind of a command element matcher.
type Kind int

const (
	// KindExact matches one literal word (Words[0]).
	KindExact Kind = iota
	// KindOneOf matches any one of Words.
	KindOneOf
	// KindUUID matches Prefix followed by a UUID.
	KindUUID
	// KindID matches Prefix followed by 1-128 letters, digits or '_'.
	KindID
	// KindName matches Prefix followed by a name (see isName).
	KindName
	// KindUnder matches a path strictly inside Dir.
	KindUnder
	// KindAny matches any non-empty argument that does not start with '-'.
	// Detect rules only.
	KindAny
)

// Matcher is one element of a rule's command (RESUME-RULE-003).
type Matcher struct {
	Kind Kind
	// Words holds the literal for KindExact and the alternatives for
	// KindOneOf.
	Words []string
	// Prefix is an exact, case-sensitive prefix for KindUUID, KindID and
	// KindName; whatever follows it is checked against the kind.
	Prefix string
	// Dir is the directory of KindUnder: absolute or starting with "~".
	Dir string
}

// Exact returns a matcher for one literal word.
func Exact(word string) Matcher { return Matcher{Kind: KindExact, Words: []string{word}} }

// OneOf returns a matcher for any one of words.
func OneOf(words ...string) Matcher {
	return Matcher{Kind: KindOneOf, Words: append([]string(nil), words...)}
}

// UUID returns a UUID matcher with an optional prefix.
func UUID(prefix string) Matcher { return Matcher{Kind: KindUUID, Prefix: prefix} }

// ID returns an ID matcher with an optional prefix.
func ID(prefix string) Matcher { return Matcher{Kind: KindID, Prefix: prefix} }

// Name returns a name matcher with an optional prefix.
func Name(prefix string) Matcher { return Matcher{Kind: KindName, Prefix: prefix} }

// Under returns a matcher for paths strictly inside dir.
func Under(dir string) Matcher { return Matcher{Kind: KindUnder, Dir: dir} }

// Any returns the detect-only matcher for any plain argument.
func Any() Matcher { return Matcher{Kind: KindAny} }

// matchEnv is what a matcher may need besides the argument.
type matchEnv struct {
	home   string
	cwd    string
	detect bool
}

// match reports whether arg fits m.
func (m Matcher) match(arg string, env matchEnv) bool {
	switch m.Kind {
	case KindExact:
		return len(m.Words) == 1 && arg == m.Words[0]
	case KindOneOf:
		for _, w := range m.Words {
			if arg == w {
				return true
			}
		}
		return false
	case KindUUID, KindID, KindName:
		rest, ok := strings.CutPrefix(arg, m.Prefix)
		if !ok {
			return false
		}
		switch m.Kind {
		case KindUUID:
			return isUUID(rest)
		case KindID:
			return isID(rest)
		default:
			return isName(rest)
		}
	case KindUnder:
		return matchUnder(m.Dir, arg, env)
	case KindAny:
		return arg != "" && !strings.HasPrefix(arg, "-")
	}
	return false
}

// isUUID reports whether s is a UUID in the 8-4-4-4-12 hex form. Either
// case of hex digit is accepted.
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
	}
	return true
}

// isID reports whether s is 1-128 ASCII letters, digits or underscores.
func isID(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_') {
			return false
		}
	}
	return true
}

// isName reports whether s is a name (for example "api-dev", "77.pts.box"
// or "infra/db"): 1-255 ASCII letters, digits and the punctuation . _ - / : @ +,
// not starting with '-' or '/', and with no "." or ".." path component.
func isName(s string) bool {
	if len(s) == 0 || len(s) > 255 || s[0] == '-' || s[0] == '/' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case c == '.', c == '_', c == '-', c == '/', c == ':', c == '@', c == '+':
		default:
			return false
		}
	}
	for _, part := range strings.Split(s, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// expandHome turns "~" and "~/x" into paths under home. It returns "" when
// the path needs a home that is unknown. Other paths are returned as is.
func expandHome(p, home string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home == "" || !filepath.IsAbs(home) {
			return ""
		}
		return filepath.Join(home, p[1:])
	}
	return p
}

// hasDotDot reports whether p has a ".." component.
func hasDotDot(p string) bool {
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

// strictlyInside reports whether p is a path inside dir and not dir itself.
// Both must be absolute and clean. The comparison is textual and
// case-sensitive.
func strictlyInside(p, dir string) bool {
	if dir == "/" {
		return p != "/" && strings.HasPrefix(p, "/")
	}
	return strings.HasPrefix(p, dir+"/")
}

// within reports whether p is dir or inside it.
func within(p, dir string) bool { return p == dir || strictlyInside(p, dir) }

// matchUnder implements KindUnder (RESUME-RULE-004).
func matchUnder(dir, arg string, env matchEnv) bool {
	d := expandHome(dir, env.home)
	if d == "" || !filepath.IsAbs(d) || hasDotDot(d) {
		return false
	}
	d = filepath.Clean(d)
	if arg == "" || hasDotDot(arg) {
		return false
	}
	p := arg
	if !filepath.IsAbs(p) {
		// A relative path names a file only for a detected command line,
		// where the program was started in cwd and will be again.
		if !env.detect || env.cwd == "" || !filepath.IsAbs(env.cwd) || hasDotDot(env.cwd) {
			return false
		}
		p = filepath.Join(env.cwd, p)
	}
	return strictlyInside(filepath.Clean(p), d)
}

// String returns the placeholder form used when describing a rule, such as
// "<uuid>" or "<path under ~/code>".
func (m Matcher) String() string {
	switch m.Kind {
	case KindExact:
		if len(m.Words) != 1 {
			return "<invalid>"
		}
		return quoteWord(m.Words[0])
	case KindOneOf:
		q := make([]string, len(m.Words))
		for i, w := range m.Words {
			q[i] = quoteWord(w)
		}
		return "<one of " + strings.Join(q, ", ") + ">"
	case KindUUID:
		return m.Prefix + "<uuid>"
	case KindID:
		return m.Prefix + "<id>"
	case KindName:
		return m.Prefix + "<name>"
	case KindUnder:
		return "<path under " + m.Dir + ">"
	case KindAny:
		return "<any argument>"
	}
	return fmt.Sprintf("<kind %d>", int(m.Kind))
}

// quoteWord quotes a word that is empty or holds a space or quote.
func quoteWord(w string) string {
	if w == "" || strings.ContainsAny(w, " \t\"'\\") {
		return strconv.Quote(w)
	}
	return w
}
