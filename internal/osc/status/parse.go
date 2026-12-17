// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package status implements the Program Status Protocol (OSC 7501), specified in
// spec/protocols/osc7501.md: parsing of reports and queries, the per-terminal record
// store with its lifetime rules, limits and eviction, and the feature-detection reply.
//
// The package is pure: it does no I/O and keeps no global state. The terminal emulator
// frames the escape sequence, hands the payload to a [Store], and writes back any reply.
package status

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"
)

// Limits from spec/protocols/osc7501.md, section "Limits".
const (
	// MaxSequence is the longest whole sequence, OSC through ST (OSC7501-LIMIT-001).
	MaxSequence = 4096
	// MaxPayload is the longest payload [Parse] accepts: MaxSequence minus the
	// 7-byte introducer "ESC ] 7501 ;" and the 2-byte "ESC \" terminator (OSC7501-LIMIT-001).
	MaxPayload = MaxSequence - len(introducer) - 2
	// MaxKeyLen is the longest key (OSC7501-LIMIT-002).
	MaxKeyLen = 16
	// MaxMsgEncoded and MaxMsgDecoded bound msg (OSC7501-LIMIT-003).
	MaxMsgEncoded = 2732
	MaxMsgDecoded = 2048
	// MaxTitleEncoded and MaxTitleDecoded bound title (OSC7501-LIMIT-004).
	MaxTitleEncoded = 256
	MaxTitleDecoded = 192
	// MaxAppLen bounds app (OSC7501-LIMIT-005).
	MaxAppLen = 32
	// MaxIDLen, MaxSegmentLen and MaxIDDepth bound id (OSC7501-LIMIT-006).
	MaxIDLen      = 128
	MaxSegmentLen = 32
	MaxIDDepth    = 8
)

const introducer = "\x1b]7501;"

// State is the value of the state key (OSC7501-KEYS-001).
type State string

// The states, plus the clear instruction (OSC7501-KEYS-001).
const (
	StateIdle    State = "idle"
	StateWorking State = "working"
	StateDone    State = "done"
	StateBlocked State = "blocked"
	StateError   State = "error"
	StateClear   State = "clear"
)

// Kind is the value of the kind key (OSC7501-KEYS-003). The empty Kind means absent.
type Kind string

// The kinds (OSC7501-KEYS-003).
const (
	KindNone       Kind = ""
	KindPermission Kind = "permission"
	KindQuestion   Kind = "question"
	KindAuth       Kind = "auth"
)

// Errors returned by [Parse]. Every error means the report has no effect
// (OSC7501-PARSE-006). ErrNoState, ErrUnknownState and ErrInvalidID are the
// "ignored" outcome; the others are the "discarded" outcome.
var (
	ErrNoState      = errors.New("osc7501: report has no state")
	ErrUnknownState = errors.New("osc7501: unknown state")
	ErrInvalidID    = errors.New("osc7501: invalid id")
	ErrLimit        = errors.New("osc7501: limit exceeded")
	ErrBase64       = errors.New("osc7501: invalid base64")
	ErrControlChar  = errors.New("osc7501: control character in text")
	ErrInvalidUTF8  = errors.New("osc7501: text is not valid UTF-8")
	ErrFraming      = errors.New("osc7501: not an OSC 7501 sequence")
	ErrInvalid      = errors.New("osc7501: invalid report")
)

// Report is one parsed OSC 7501 sequence. A report produced by [Parse] is normalised:
// Kind is set only for blocked, Progress only for working and blocked, and every
// field satisfies the spec's value rules.
type Report struct {
	// Query is true for a feature-detection query (OSC7501-QUERY-001); all other
	// fields are then zero.
	Query bool
	State State
	// ID is the addressed record; "" is the root (OSC7501-KEYS-002).
	ID   string
	Kind Kind
	// Progress is 0..100 when HasProgress; absent means indeterminate (OSC7501-KEYS-004).
	Progress    int
	HasProgress bool
	App         string
	Title       string
	HasTitle    bool
	Msg         string
	HasMsg      bool
}

// Terminator is the string terminator of a sequence (OSC7501-PARSE-001).
type Terminator int

const (
	// TermST is ESC \.
	TermST Terminator = iota
	// TermBEL is BEL (0x07).
	TermBEL
)

func (t Terminator) String() string {
	if t == TermBEL {
		return "\x07"
	}
	return "\x1b\\"
}

// known keys, indexed for the last-value-wins table (OSC7501-PARSE-005).
const (
	keyState = iota
	keyID
	keyKind
	keyProgress
	keyApp
	keyTitle
	keyMsg
	numKeys
)

func knownKey(k []byte) int {
	switch string(k) {
	case "state":
		return keyState
	case "id":
		return keyID
	case "kind":
		return keyKind
	case "progress":
		return keyProgress
	case "app":
		return keyApp
	case "title":
		return keyTitle
	case "msg":
		return keyMsg
	}
	return -1
}

// Parse parses the payload of an OSC 7501 sequence: the bytes after "7501;" and
// before the terminator. Because the terminator is unknown here, the payload is
// limited to [MaxPayload] bytes (OSC7501-LIMIT-001). Use [ParseSequence] when the
// whole sequence is available.
//
// Covers OSC7501-PARSE-002..007, OSC7501-TEXT-001..003, OSC7501-KEYS-001..006, OSC7501-LIMIT-001..006
// and OSC7501-QUERY-001.
func Parse(payload []byte) (Report, error) {
	if len(payload) > MaxPayload {
		return Report{}, fmt.Errorf("%w: payload is %d bytes, max %d", ErrLimit, len(payload), MaxPayload)
	}
	return parsePayload(payload)
}

// ParseSequence parses a whole sequence, from ESC ] through either terminator, and
// reports which terminator it used (OSC7501-PARSE-001). The sequence may be at most
// [MaxSequence] bytes (OSC7501-LIMIT-001).
func ParseSequence(seq []byte) (Report, Terminator, error) {
	if len(seq) > MaxSequence {
		return Report{}, TermST, fmt.Errorf("%w: sequence is %d bytes, max %d", ErrLimit, len(seq), MaxSequence)
	}
	if !bytes.HasPrefix(seq, []byte(introducer)) {
		return Report{}, TermST, ErrFraming
	}
	body := seq[len(introducer):]
	var term Terminator
	switch {
	case bytes.HasSuffix(body, []byte("\x1b\\")):
		term, body = TermST, body[:len(body)-2]
	case bytes.HasSuffix(body, []byte("\x07")):
		term, body = TermBEL, body[:len(body)-1]
	default:
		return Report{}, TermST, fmt.Errorf("%w: missing terminator", ErrFraming)
	}
	if bytes.IndexByte(body, 0x1b) >= 0 || bytes.IndexByte(body, 0x07) >= 0 {
		return Report{}, term, fmt.Errorf("%w: terminator inside payload", ErrFraming)
	}
	r, err := parsePayload(body)
	return r, term, err
}

// trim removes the whitespace around keys and values, which is only the
// space character (OSC7501-PARSE-002).
func trim(b []byte) []byte {
	return bytes.Trim(b, " ")
}

func isKey(k []byte) bool {
	if len(k) == 0 {
		return false
	}
	for _, c := range k {
		if c < 'a' || c > 'z' {
			return false
		}
	}
	return true
}

func isAlnum(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

// isValueByte is the value set [A-Za-z0-9_.,+/=-] (OSC7501-PARSE-002).
func isValueByte(c byte) bool {
	return isAlnum(c) || c == '_' || c == '.' || c == ',' || c == '+' || c == '/' || c == '=' || c == '-'
}

// isIdentByte is the set [A-Za-z0-9_.+-] used by id segments and app.
func isIdentByte(c byte) bool {
	return isAlnum(c) || c == '_' || c == '.' || c == '+' || c == '-'
}

func parsePayload(payload []byte) (Report, error) {
	// Query: the payload is exactly "?" (OSC7501-QUERY-001).
	if string(payload) == "?" {
		return Report{Query: true}, nil
	}

	var vals [numKeys][]byte
	var have [numKeys]bool
	rest := payload
	for {
		field := rest
		i := bytes.IndexByte(rest, ':')
		if i >= 0 {
			field, rest = rest[:i], rest[i+1:]
		}
		if err := takePair(field, &vals, &have); err != nil {
			return Report{}, err
		}
		if i < 0 {
			break
		}
	}

	var r Report
	// state (OSC7501-KEYS-001).
	if !have[keyState] {
		return Report{}, ErrNoState
	}
	switch s := State(vals[keyState]); s {
	case StateIdle, StateWorking, StateDone, StateBlocked, StateError, StateClear:
		r.State = s
	default:
		return Report{}, fmt.Errorf("%w: %q", ErrUnknownState, vals[keyState])
	}
	// id (OSC7501-KEYS-002, OSC7501-LIMIT-006): every occurrence was
	// checked by takePair.
	if have[keyID] {
		r.ID = string(vals[keyID])
	}
	// app (OSC7501-KEYS-005); its length was checked by takePair.
	if have[keyApp] && validApp(vals[keyApp]) {
		r.App = string(vals[keyApp])
	}
	// title and msg (OSC7501-TEXT-001..003, OSC7501-LIMIT-003, OSC7501-LIMIT-004).
	// An empty value is the same as an absent key (OSC7501-TEXT-003).
	if have[keyTitle] && len(vals[keyTitle]) > 0 {
		t, err := decodeText("title", vals[keyTitle], MaxTitleEncoded, MaxTitleDecoded)
		if err != nil {
			return Report{}, err
		}
		r.Title, r.HasTitle = t, true
	}
	if have[keyMsg] && len(vals[keyMsg]) > 0 {
		m, err := decodeText("msg", vals[keyMsg], MaxMsgEncoded, MaxMsgDecoded)
		if err != nil {
			return Report{}, err
		}
		r.Msg, r.HasMsg = m, true
	}
	// kind (OSC7501-KEYS-003).
	if have[keyKind] && r.State == StateBlocked {
		switch k := Kind(vals[keyKind]); k {
		case KindPermission, KindQuestion, KindAuth:
			r.Kind = k
		}
	}
	// progress (OSC7501-KEYS-004).
	if have[keyProgress] && (r.State == StateWorking || r.State == StateBlocked) {
		r.Progress, r.HasProgress = parseProgress(vals[keyProgress])
	}
	return r, nil
}

// takePair checks one ":"-separated field and, when it is a well-formed pair
// of a known key, records its value; the last occurrence wins
// (OSC7501-PARSE-005). The checks run in the order of OSC7501-PARSE-003:
// missing "=", key length, key characters, the per-occurrence checks of the
// key, then the value characters. An error discards or ignores the report.
func takePair(field []byte, vals *[numKeys][]byte, have *[numKeys]bool) error {
	eq := bytes.IndexByte(field, '=')
	if eq < 0 {
		return nil
	}
	k, v := trim(field[:eq]), trim(field[eq+1:])
	if len(k) > MaxKeyLen {
		return fmt.Errorf("%w: key is %d bytes, max %d", ErrLimit, len(k), MaxKeyLen)
	}
	if !isKey(k) {
		return nil
	}
	idx := knownKey(k)
	switch idx {
	case keyID:
		if err := checkID(v); err != nil {
			return err
		}
	case keyApp:
		if len(v) > MaxAppLen {
			return fmt.Errorf("%w: app is %d bytes, max %d", ErrLimit, len(v), MaxAppLen)
		}
	case keyTitle:
		if len(v) > MaxTitleEncoded {
			return fmt.Errorf("%w: title is %d bytes encoded, max %d", ErrLimit, len(v), MaxTitleEncoded)
		}
	case keyMsg:
		if len(v) > MaxMsgEncoded {
			return fmt.Errorf("%w: msg is %d bytes encoded, max %d", ErrLimit, len(v), MaxMsgEncoded)
		}
	}
	if idx < 0 || !validValue(v) {
		return nil
	}
	vals[idx], have[idx] = v, true
	return nil
}

func validValue(v []byte) bool {
	for _, c := range v {
		if !isValueByte(c) {
			return false
		}
	}
	return true
}

func validApp(a []byte) bool {
	if len(a) == 0 || len(a) > MaxAppLen {
		return false
	}
	for _, c := range a {
		if !isIdentByte(c) {
			return false
		}
	}
	return true
}

// checkID enforces the id grammar (OSC7501-KEYS-002) and its limits (OSC7501-LIMIT-006).
func checkID(id []byte) error {
	if len(id) > MaxIDLen {
		return fmt.Errorf("%w: id is %d bytes, max %d", ErrLimit, len(id), MaxIDLen)
	}
	if bytes.Count(id, []byte{'/'})+1 > MaxIDDepth {
		return fmt.Errorf("%w: id is deeper than %d", ErrLimit, MaxIDDepth)
	}
	for _, seg := range bytes.Split(id, []byte{'/'}) {
		if len(seg) > MaxSegmentLen {
			return fmt.Errorf("%w: id segment is %d bytes, max %d", ErrLimit, len(seg), MaxSegmentLen)
		}
		if len(seg) == 0 {
			return fmt.Errorf("%w: empty segment in %q", ErrInvalidID, id)
		}
		for _, c := range seg {
			if !isIdentByte(c) {
				return fmt.Errorf("%w: %q", ErrInvalidID, id)
			}
		}
	}
	return nil
}

// ValidID reports whether id is a valid non-root id (OSC7501-KEYS-002, OSC7501-LIMIT-006).
func ValidID(id string) bool { return checkID([]byte(id)) == nil }

// parseProgress implements OSC7501-KEYS-004: digits only, value 0..100.
func parseProgress(v []byte) (int, bool) {
	if len(v) == 0 {
		return 0, false
	}
	n := 0
	for _, c := range v {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
		if n > 100 {
			return 0, false
		}
	}
	return n, true
}

// decodeText implements OSC7501-TEXT-001..003 with the encoded size checked
// before decoding (OSC7501-LIMIT-003, OSC7501-LIMIT-004).
func decodeText(key string, v []byte, maxEnc, maxDec int) (string, error) {
	if len(v) > maxEnc {
		return "", fmt.Errorf("%w: %s is %d bytes encoded, max %d", ErrLimit, key, len(v), maxEnc)
	}
	// Fully padded or not padded at all, and the unused bits of the last
	// character must be zero (OSC7501-TEXT-001).
	enc := base64.RawStdEncoding.Strict()
	if bytes.IndexByte(v, '=') >= 0 {
		enc = base64.StdEncoding.Strict()
	}
	buf := make([]byte, enc.DecodedLen(len(v)))
	n, err := enc.Decode(buf, v)
	if err != nil {
		return "", fmt.Errorf("%w: %s: %v", ErrBase64, key, err)
	}
	buf = buf[:n]
	if n > maxDec {
		return "", fmt.Errorf("%w: %s is %d bytes decoded, max %d", ErrLimit, key, n, maxDec)
	}
	if !utf8.Valid(buf) {
		return "", fmt.Errorf("%w: %s", ErrInvalidUTF8, key)
	}
	for _, c := range string(buf) {
		if isControl(c) {
			return "", fmt.Errorf("%w: %s contains U+%04X", ErrControlChar, key, c)
		}
	}
	return string(buf), nil
}

// isControl is the forbidden set of OSC7501-TEXT-002.
func isControl(c rune) bool {
	return c <= 0x1f || c >= 0x7f && c <= 0x9f
}

// Validate checks that r obeys every value rule a parsed report obeys
// (OSC7501-PARSE-007), so that hand-built reports can be applied safely.
func (r Report) Validate() error {
	if r.Query {
		if r != (Report{Query: true}) {
			return fmt.Errorf("%w: query with fields", ErrInvalid)
		}
		return nil
	}
	switch r.State {
	case StateIdle, StateWorking, StateDone, StateBlocked, StateError, StateClear:
	default:
		return fmt.Errorf("%w: %q", ErrUnknownState, r.State)
	}
	if r.ID != "" {
		if err := checkID([]byte(r.ID)); err != nil {
			return err
		}
	}
	switch r.Kind {
	case KindNone:
	case KindPermission, KindQuestion, KindAuth:
		if r.State != StateBlocked {
			return fmt.Errorf("%w: kind on %s", ErrInvalid, r.State)
		}
	default:
		return fmt.Errorf("%w: kind %q", ErrInvalid, r.Kind)
	}
	if !r.HasProgress && r.Progress != 0 {
		return fmt.Errorf("%w: progress set but not present", ErrInvalid)
	}
	if r.HasProgress {
		if r.Progress < 0 || r.Progress > 100 {
			return fmt.Errorf("%w: progress %d", ErrInvalid, r.Progress)
		}
		if r.State != StateWorking && r.State != StateBlocked {
			return fmt.Errorf("%w: progress on %s", ErrInvalid, r.State)
		}
	}
	if r.App != "" && !validApp([]byte(r.App)) {
		return fmt.Errorf("%w: app %q", ErrInvalid, r.App)
	}
	if err := checkText("title", r.Title, r.HasTitle, MaxTitleDecoded); err != nil {
		return err
	}
	return checkText("msg", r.Msg, r.HasMsg, MaxMsgDecoded)
}

func checkText(key, s string, has bool, maxDec int) error {
	if !has {
		if s != "" {
			return fmt.Errorf("%w: %s set but not present", ErrInvalid, key)
		}
		return nil
	}
	if s == "" {
		return fmt.Errorf("%w: %s present but empty", ErrInvalid, key) // OSC7501-TEXT-003
	}
	if len(s) > maxDec {
		return fmt.Errorf("%w: %s too long", ErrLimit, key)
	}
	if !utf8.ValidString(s) {
		return fmt.Errorf("%w: %s", ErrInvalidUTF8, key)
	}
	for _, c := range s {
		if isControl(c) {
			return fmt.Errorf("%w: %s", ErrControlChar, key)
		}
	}
	return nil
}

// AppendPayload appends the canonical payload of r (OSC7501-PARSE-008).
func (r Report) AppendPayload(b []byte) []byte {
	if r.Query {
		return append(b, '?')
	}
	b = append(b, "state="...)
	b = append(b, r.State...)
	if r.ID != "" {
		b = append(append(b, ":id="...), r.ID...)
	}
	if r.Kind != KindNone {
		b = append(append(b, ":kind="...), r.Kind...)
	}
	if r.HasProgress {
		b = strconv.AppendInt(append(b, ":progress="...), int64(r.Progress), 10)
	}
	if r.App != "" {
		b = append(append(b, ":app="...), r.App...)
	}
	if r.HasTitle {
		b = base64.StdEncoding.AppendEncode(append(b, ":title="...), []byte(r.Title))
	}
	if r.HasMsg {
		b = base64.StdEncoding.AppendEncode(append(b, ":msg="...), []byte(r.Msg))
	}
	return b
}

// AppendSequence appends the whole sequence for r with terminator t (OSC7501-PARSE-001).
func (r Report) AppendSequence(b []byte, t Terminator) []byte {
	b = append(b, introducer...)
	b = r.AppendPayload(b)
	return append(b, t.String()...)
}
