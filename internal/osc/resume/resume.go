// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

// Package resume implements the Program Resume Protocol (OSC 7577): report
// verification, the per-pane record store and the rules for building a
// restore command. The normative spec is spec/protocols/osc7577.md.
//
// The package is pure: it performs no terminal I/O and starts no processes.
package resume

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Limits and constants.
const (
	// MaxBodyBytes is the parser limit for a body (OSC7577-MAC-003). It is
	// larger than any body of a 2048-byte full sequence.
	MaxBodyBytes = 4096
	// MinSequenceBytes is the full-sequence length every terminal must
	// accept (OSC7577-MAC-003).
	MinSequenceBytes = 2048
	// MaxArgv is the policy limit on argv elements (OSC7577-RECORD-006).
	MaxArgv = 256
	// MinArgv is the number of argv elements that must always be accepted
	// (OSC7577-RECORD-006).
	MinArgv = 64
	// MaxRecords is the per-pane record capacity (OSC7577-RECORD-005).
	MaxRecords = 32
	// TimeWindow is the allowed clock skew (OSC7577-TIME-001).
	TimeWindow = 60 * time.Second
	// MaxPID is the largest representable pid (OSC7577-VALIDATE-001).
	MaxPID = 1<<31 - 1
	// EnvToken is the environment variable carrying the token
	// (OSC7577-TOKEN-002).
	EnvToken = "OSC7577_TOKEN"
)

// Outcome is the result of verifying or applying a report.
type Outcome int

const (
	// Ignored: the report has no effect at all (zero value, the safe default).
	Ignored Outcome = iota
	// Rejected: authenticated but refused; removes the owner's records
	// (OSC7577-RECORD-002).
	Rejected
	// Accepted: the report creates, replaces or clears a record.
	Accepted
)

func (o Outcome) String() string {
	switch o {
	case Ignored:
		return "ignored"
	case Rejected:
		return "rejected"
	case Accepted:
		return "accepted"
	}
	return "Outcome(" + strconv.Itoa(int(o)) + ")"
}

// Report is the decoded content of a report. Fields are filled as far as
// verification got; Reason explains an Ignored or Rejected outcome.
type Report struct {
	// Pid is the owner, or 0 when there is no usable pid.
	Pid int
	// Time is the report's time in Unix seconds (set once the time check ran).
	Time int64
	// Argv is the decoded argument vector (nil for a clear).
	Argv []string
	// Cwd is the decoded working directory, or "".
	Cwd string
	// Clear is true for a clear report.
	Clear bool
	// Need lists the keys named in need.
	Need []string
	// Reason is a short, token-free explanation when not accepted.
	Reason string
}

// implemented lists the keys nemo implements (OSC7577-VALIDATE-006).
var implemented = map[string]bool{
	"pid": true, "time": true, "argv": true, "cwd": true,
	"clear": true, "need": true, "mac": true,
}

// ComputeMAC returns the lowercase hex SHA-256 of prefix ":" token, where
// prefix is the body before ":mac=" (OSC7577-MAC-001). It is a plain
// secret-suffix hash, deliberately not an HMAC.
func ComputeMAC(prefix []byte, token string) string {
	h := sha256.New()
	h.Write(prefix)
	h.Write([]byte{':'})
	h.Write([]byte(token))
	return hex.EncodeToString(h.Sum(nil))
}

// Sign appends ":mac=<mac>" to a prefix, producing a full body. It exists
// for tests and for tools that emit reports.
func Sign(prefix []byte, token string) []byte {
	out := make([]byte, 0, len(prefix)+69)
	out = append(out, prefix...)
	out = append(out, ":mac="...)
	return append(out, ComputeMAC(prefix, token)...)
}

func isLowerHex(b []byte) bool {
	if len(b) != 64 {
		return false
	}
	for _, c := range b {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func isKey(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return true
}

func isValue(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '_', c == '.', c == ',', c == '+', c == '/', c == '=', c == '-':
		default:
			return false
		}
	}
	return true
}

// isPosInt reports whether s matches [1-9][0-9]*.
func isPosInt(s string) bool {
	if s == "" || s[0] < '1' || s[0] > '9' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// Verify checks one report body (the bytes between "7577;" and the string
// terminator) against the pane's token at time now.
//
// Order: size (OSC7577-MAC-003), reserved "?" (OSC7577-PARSE-002), mac
// placement and value (OSC7577-PARSE-003, OSC7577-MAC-001, OSC7577-MAC-002),
// time window (OSC7577-TIME-001); any failure so far is Ignored. Then strict
// parsing and validation (OSC7577-PARSE-004/005, OSC7577-VALIDATE-*,
// OSC7577-RECORD-006); a failure is Rejected. The per-pid ordering check
// (OSC7577-TIME-002) and record capacity need state and are applied by
// Store.Apply.
func Verify(payload []byte, token string, now time.Time) (Report, Outcome) {
	var r Report
	if len(payload) > MaxBodyBytes {
		r.Reason = "body exceeds parser limit"
		return r, Ignored
	}
	if len(payload) == 1 && payload[0] == '?' {
		r.Reason = "reserved query body"
		return r, Ignored
	}
	if !ValidToken(token) {
		r.Reason = "no valid token"
		return r, Ignored
	}
	i := bytes.LastIndex(payload, []byte(":mac="))
	if i < 0 {
		r.Reason = "no trailing mac"
		return r, Ignored
	}
	prefix, mac := payload[:i], payload[i+len(":mac="):]
	if !isLowerHex(mac) {
		r.Reason = "mac is not 64 lowercase hex digits"
		return r, Ignored
	}
	want := ComputeMAC(prefix, token)
	if subtle.ConstantTimeCompare([]byte(want), mac) != 1 {
		r.Reason = "mac mismatch"
		return r, Ignored
	}

	pairs := strings.Split(string(prefix), ":")

	// Time check: first "time" pair only (OSC7577-TIME-001).
	found := false
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		if !ok || k != "time" {
			continue
		}
		found = true
		if !isPosInt(v) {
			r.Reason = "time is not a positive integer"
			return r, Ignored
		}
		t, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			r.Reason = "time out of range"
			return r, Ignored
		}
		n := now.Unix()
		w := int64(TimeWindow / time.Second)
		// Overflow-safe |t-n| > w.
		if (t > n && t-n > w) || (n > t && n-t > w) {
			r.Reason = "time outside window"
			return r, Ignored
		}
		r.Time = t
		break
	}
	if !found {
		r.Reason = "no time"
		return r, Ignored
	}

	// Strict parse. Extract the owner first so a rejection can still name it.
	seen := map[string]int{}
	vals := map[string]string{}
	malformed := ""
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		if !ok || !isKey(k) || !isValue(v) {
			if malformed == "" {
				malformed = "malformed pair"
			}
			continue
		}
		seen[k]++
		if seen[k] == 1 {
			vals[k] = v
		}
	}
	// A repeated pid still names an owner: the first occurrence, as the
	// reference does (OSC7577-VALIDATE-001).
	if seen["pid"] >= 1 && isPosInt(vals["pid"]) {
		if n, err := strconv.ParseInt(vals["pid"], 10, 64); err == nil && n <= MaxPID {
			r.Pid = int(n)
		}
	}
	reject := func(why string) (Report, Outcome) {
		r.Reason = why
		r.Argv, r.Cwd, r.Clear, r.Need = nil, "", false, nil
		return r, Rejected
	}
	if malformed != "" {
		return reject(malformed)
	}
	for k, n := range seen {
		if n > 1 {
			return reject("repeated key " + k)
		}
	}
	if seen["mac"] > 0 {
		return reject("repeated key mac")
	}
	pv, ok := vals["pid"]
	if !ok {
		return reject("missing pid")
	}
	if !isPosInt(pv) {
		return reject("pid does not fit its key")
	}
	if r.Pid == 0 {
		return reject("pid too large")
	}
	if nv, ok := vals["need"]; ok {
		names := strings.Split(nv, ",")
		for _, n := range names {
			if !isKey(n) {
				return reject("need does not fit its key")
			}
		}
		for _, n := range names {
			if !implemented[n] {
				return reject("needed key not implemented: " + n)
			}
		}
		r.Need = names
	}
	av, hasArgv := vals["argv"]
	cv, hasClear := vals["clear"]
	if hasArgv == hasClear {
		return reject("need exactly one of argv and clear")
	}
	if hasClear {
		if cv != "1" {
			return reject("clear must be 1")
		}
		if _, ok := vals["cwd"]; ok {
			// cwd with clear still has to fit its key.
			if _, err := decodeAbs(vals["cwd"]); err != "" {
				return reject(err)
			}
		}
		r.Clear = true
		return r, Accepted
	}
	if av == "" {
		return reject("empty argv")
	}
	elems := strings.Split(av, ",")
	if len(elems) > MaxArgv {
		return reject("too many argv elements")
	}
	argv := make([]string, len(elems))
	for j, e := range elems {
		s, why := decodeText(e)
		if why != "" {
			return reject("argv: " + why)
		}
		argv[j] = s
	}
	if why := checkProgram(argv[0]); why != "" {
		return reject(why)
	}
	if v, ok := vals["cwd"]; ok {
		s, why := decodeAbs(v)
		if why != "" {
			return reject(why)
		}
		r.Cwd = s
	}
	r.Argv = argv
	return r, Accepted
}

// checkProgram enforces OSC7577-VALIDATE-003/004 on argv[0].
func checkProgram(p string) string {
	switch {
	case p == "":
		return "empty program name"
	case strings.HasPrefix(p, "/"):
		return ""
	case strings.Contains(p, "/"):
		return "program is a relative path"
	case strings.HasPrefix(p, "-"):
		return "program name starts with -"
	}
	return ""
}

// decodeAbs decodes a cwd value (OSC7577-VALIDATE-007).
func decodeAbs(v string) (string, string) {
	s, why := decodeText(v)
	if why != "" {
		return "", "cwd: " + why
	}
	if !strings.HasPrefix(s, "/") {
		return "", "cwd is not absolute"
	}
	return s, ""
}

// decodeText decodes one base64 text element (OSC7577-VALIDATE-005).
// Padding is optional but must be exact when present; decoding is strict.
func decodeText(v string) (string, string) {
	var b []byte
	var err error
	if strings.Contains(v, "=") {
		b, err = base64.StdEncoding.Strict().DecodeString(v)
	} else {
		b, err = base64.RawStdEncoding.Strict().DecodeString(v)
	}
	if err != nil {
		return "", "bad base64"
	}
	if !utf8.Valid(b) {
		return "", "not UTF-8"
	}
	s := string(b)
	for _, c := range s {
		if c < 0x20 || c == 0x7f || (c >= 0x80 && c <= 0x9f) {
			return "", "control character"
		}
	}
	return s, ""
}
