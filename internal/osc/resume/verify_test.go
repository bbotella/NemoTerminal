// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package resume

import (
	"encoding/base64"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	docToken = "dummy-token-replace-me"
	docTime  = 1795543200
)

var docNow = time.Unix(docTime, 0)

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func signed(prefix string) []byte { return Sign([]byte(prefix), docToken) }

func TestDocVectors(t *testing.T) {
	cases := []struct {
		name string
		body string
		want Report
	}{
		// covers: OSC7577-MAC-004, OSC7577-MAC-001, OSC7577-VALIDATE-003
		{"nvim", "pid=74877:time=1795543200:argv=bnZpbQ==,LVM=,L2hvbWUvdXNlci8ubG9jYWwvc3RhdGUvbnZpbS9zZXNzaW9ucy84ZjJjMWQudmlt:mac=9dbb99bfb856749a87563839d7ce9062818d78cf25909db93f309e0cd3b1909b",
			Report{Pid: 74877, Time: docTime, Argv: []string{"nvim", "-S", "/home/user/.local/state/nvim/sessions/8f2c1d.vim"}}},
		// covers: OSC7577-MAC-004, OSC7577-VALIDATE-002
		{"clear", "pid=74877:time=1795543200:clear=1:mac=c30603369f98fef581a4098be889175b0c74f0641e49f8b25f4326cb38f97c93",
			Report{Pid: 74877, Time: docTime, Clear: true}},
		// covers: OSC7577-MAC-004, OSC7577-VALIDATE-007
		{"lazygit", "pid=74877:time=1795543200:argv=bGF6eWdpdA==:cwd=L2hvbWUvdXNlci9zcmMvcHJvamVjdA==:mac=35cb909805c380336efd3689a125acc774a9dec8422a1d21492ebec06ca758e1",
			Report{Pid: 74877, Time: docTime, Argv: []string{"lazygit"}, Cwd: "/home/user/src/project"}},
		// covers: OSC7577-MAC-004
		{"wrapper", "pid=90412:time=1795543200:argv=cmVzdW1lLXdyYXA=,c3No,ZGV2Ym94:mac=e76149d0ba54a83570ffab0583867dacdfa23928ba9d18604f0badea88b62b65",
			Report{Pid: 90412, Time: docTime, Argv: []string{"resume-wrap", "ssh", "devbox"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, o := Verify([]byte(c.body), docToken, docNow)
			if o != Accepted {
				t.Fatalf("outcome %v (%s), want accepted", o, got.Reason)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
			i := strings.LastIndex(c.body, ":mac=")
			if m := ComputeMAC([]byte(c.body[:i]), docToken); m != c.body[i+5:] {
				t.Fatalf("ComputeMAC = %s", m)
			}
		})
	}
}

func TestVerifyOutcomes(t *testing.T) {
	T := strconv.Itoa(docTime)
	zero := strings.Repeat("0", 64)
	long := strings.Repeat("A", MaxBodyBytes)
	manyArgs := func(n int) string {
		e := make([]string, n)
		for i := range e {
			e[i] = "eA" // "x"
		}
		e[0] = "bnZpbQ"
		return strings.Join(e, ",")
	}
	// A body exactly filling a 2048-byte sequence: ESC ] 7577 ; body ESC \ = 9 bytes overhead.
	fill := func() []byte {
		p := "pid=1:time=" + T + ":argv=bnZpbQ==:x="
		need := MinSequenceBytes - 9 - len(p) - 69
		return signed(p + strings.Repeat("a", need))
	}()
	cases := []struct {
		name string
		body []byte
		tok  string
		now  time.Time
		want Outcome
		pid  int
	}{
		// covers: OSC7577-PARSE-001
		{"minimal argv", signed("pid=1:time=" + T + ":argv=bnZpbQ"), docToken, docNow, Accepted, 1},
		// covers: OSC7577-PARSE-001
		{"keys any order", signed("argv=bnZpbQ:time=" + T + ":pid=7"), docToken, docNow, Accepted, 7},
		// covers: OSC7577-PARSE-001
		{"whitespace not trimmed", signed("pid=1:time=" + T + ": argv=bnZpbQ"), docToken, docNow, Rejected, 1},
		// covers: OSC7577-PARSE-002
		{"reserved query", []byte("?"), docToken, docNow, Ignored, 0},
		// covers: OSC7577-PARSE-003, OSC7577-MAC-002
		{"wrong mac", []byte("pid=74877:time=" + T + ":argv=bnZpbQ==:mac=" + zero), docToken, docNow, Ignored, 0},
		// covers: OSC7577-PARSE-003
		{"no mac", []byte("pid=74877:time=" + T + ":argv=bnZpbQ=="), docToken, docNow, Ignored, 0},
		// covers: OSC7577-PARSE-003
		{"mac not last", []byte("mac=" + ComputeMAC([]byte("pid=74877:time="+T+":argv=bnZpbQ=="), docToken) + ":pid=74877:time=" + T + ":argv=bnZpbQ=="), docToken, docNow, Ignored, 0},
		// covers: OSC7577-PARSE-003
		{"uppercase mac", []byte("pid=1:time=" + T + ":clear=1:mac=" + strings.ToUpper(ComputeMAC([]byte("pid=1:time="+T+":clear=1"), docToken))), docToken, docNow, Ignored, 0},
		// covers: OSC7577-PARSE-003
		{"trailing byte after mac", append(signed("pid=1:time="+T+":clear=1"), 'x'), docToken, docNow, Ignored, 0},
		// covers: OSC7577-MAC-002
		{"other token", signed("pid=1:time=" + T + ":clear=1"), "another-token-of-22-chars", docNow, Ignored, 0},
		// covers: OSC7577-PARSE-004
		{"pair without =", signed("pid=1:time=" + T + ":clear=1:junk"), docToken, docNow, Rejected, 1},
		// covers: OSC7577-PARSE-004
		{"uppercase key", signed("pid=1:time=" + T + ":clear=1:Foo=1"), docToken, docNow, Rejected, 1},
		// covers: OSC7577-PARSE-004
		{"bad value byte", signed("pid=1:time=" + T + ":clear=1:foo=a;b"), docToken, docNow, Rejected, 1},
		// covers: OSC7577-PARSE-004
		{"empty pair", signed("pid=1:time=" + T + "::clear=1"), docToken, docNow, Rejected, 1},
		// covers: OSC7577-PARSE-004
		{"repeated key", signed("pid=1:time=" + T + ":clear=1:clear=1"), docToken, docNow, Rejected, 1},
		// covers: OSC7577-PARSE-004
		{"repeated mac", signed("pid=1:time=" + T + ":clear=1:mac=" + zero), docToken, docNow, Rejected, 1},
		// covers: OSC7577-PARSE-004, OSC7577-TIME-001
		{"repeated time", signed("pid=1:time=" + T + ":time=" + T + ":clear=1"), docToken, docNow, Rejected, 1},
		// covers: OSC7577-PARSE-005
		{"unknown key ignored", signed("pid=1:time=" + T + ":clear=1:later=abc"), docToken, docNow, Accepted, 1},
		// covers: OSC7577-VALIDATE-001
		{"missing pid", signed("time=" + T + ":clear=1"), docToken, docNow, Rejected, 0},
		// covers: OSC7577-VALIDATE-001
		{"pid leading zero", signed("pid=01:time=" + T + ":clear=1"), docToken, docNow, Rejected, 0},
		// covers: OSC7577-VALIDATE-001
		{"pid zero", signed("pid=0:time=" + T + ":clear=1"), docToken, docNow, Rejected, 0},
		// covers: OSC7577-VALIDATE-001
		{"pid max", signed("pid=2147483647:time=" + T + ":clear=1"), docToken, docNow, Accepted, MaxPID},
		// covers: OSC7577-VALIDATE-001
		{"pid too large", signed("pid=2147483648:time=" + T + ":clear=1"), docToken, docNow, Rejected, 0},
		// covers: OSC7577-VALIDATE-001
		{"pid repeated", signed("pid=1:pid=1:time=" + T + ":clear=1"), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-001
		{"pid repeated, first is owner", signed("pid=7:pid=1:time=" + T + ":clear=1"), docToken, docNow, Rejected, 7},
		// covers: OSC7577-VALIDATE-001
		{"pid repeated, unusable first", signed("pid=x7:pid=1:time=" + T + ":clear=1"), docToken, docNow, Rejected, 0},
		// covers: OSC7577-VALIDATE-002
		{"argv and clear", signed("pid=74877:time=" + T + ":argv=bnZpbQ==:clear=1"), docToken, docNow, Rejected, 74877},
		// covers: OSC7577-VALIDATE-002
		{"neither", signed("pid=1:time=" + T), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-002
		{"clear=2", signed("pid=1:time=" + T + ":clear=2"), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-003
		{"empty argv", signed("pid=1:time=" + T + ":argv="), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-003
		{"empty first element", signed("pid=1:time=" + T + ":argv=,bnZpbQ"), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-003
		{"empty middle element", signed("pid=1:time=" + T + ":argv=YQ,,Yg"), docToken, docNow, Accepted, 1},
		// covers: OSC7577-VALIDATE-004
		{"relative program", signed("pid=74877:time=" + T + ":argv=Li9ydW4uc2g="), docToken, docNow, Rejected, 74877},
		// covers: OSC7577-VALIDATE-004
		{"subdir program", signed("pid=1:time=" + T + ":argv=" + b64("bin/tool")), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-004
		{"dash program", signed("pid=1:time=" + T + ":argv=" + b64("-sh")), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-004
		{"absolute program", signed("pid=1:time=" + T + ":argv=" + b64("/usr/bin/vim")), docToken, docNow, Accepted, 1},
		// covers: OSC7577-VALIDATE-004
		{"dash later arg ok", signed("pid=1:time=" + T + ":argv=" + b64("vim") + "," + b64("-R")), docToken, docNow, Accepted, 1},
		// covers: OSC7577-VALIDATE-005
		{"padding omitted", signed("pid=1:time=" + T + ":argv=bnZpbQ"), docToken, docNow, Accepted, 1},
		// covers: OSC7577-VALIDATE-005
		{"short padding", signed("pid=1:time=" + T + ":argv=bnZpbQ="), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-005
		{"extra padding", signed("pid=1:time=" + T + ":argv=bnZpbQ==="), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-005
		{"urlsafe alphabet", signed("pid=1:time=" + T + ":argv=bnZpbQ,_-8"), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-005
		{"nonzero pad bits", signed("pid=1:time=" + T + ":argv=bnZpbR"), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-005
		{"not utf8", signed("pid=1:time=" + T + ":argv=" + b64("\xff\xfe")), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-005
		{"newline", signed("pid=1:time=" + T + ":argv=" + b64("a\nb")), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-005
		{"DEL", signed("pid=1:time=" + T + ":argv=" + b64("vim") + "," + b64("a\x7f")), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-005
		{"C1", signed("pid=1:time=" + T + ":argv=" + b64("vim") + "," + b64("a\u0085")), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-005
		{"non-ascii ok", signed("pid=1:time=" + T + ":argv=" + b64("vim") + "," + b64("héllo ü")), docToken, docNow, Accepted, 1},
		// covers: OSC7577-VALIDATE-006
		{"need unknown", signed("pid=74877:time=" + T + ":argv=bnZpbQ==:need=later"), docToken, docNow, Rejected, 74877},
		// covers: OSC7577-VALIDATE-006
		{"need known", signed("pid=1:time=" + T + ":argv=bnZpbQ==:cwd=" + b64("/") + ":need=cwd,argv"), docToken, docNow, Accepted, 1},
		// covers: OSC7577-VALIDATE-006
		{"need empty", signed("pid=1:time=" + T + ":argv=bnZpbQ==:need="), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-006
		{"need empty name", signed("pid=1:time=" + T + ":argv=bnZpbQ==:need=cwd,"), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-007
		{"relative cwd", signed("pid=74877:time=" + T + ":argv=bnZpbQ==:cwd=cHJvamVjdA=="), docToken, docNow, Rejected, 74877},
		// covers: OSC7577-VALIDATE-007
		{"empty cwd", signed("pid=1:time=" + T + ":argv=bnZpbQ==:cwd="), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-007
		{"two cwd elements", signed("pid=1:time=" + T + ":argv=bnZpbQ==:cwd=" + b64("/a") + "," + b64("/b")), docToken, docNow, Rejected, 1},
		// covers: OSC7577-VALIDATE-008
		{"env key ignored", signed("pid=1:time=" + T + ":argv=bnZpbQ==:env=" + b64("A=1")), docToken, docNow, Accepted, 1},
		// covers: OSC7577-MAC-003
		{"over parser limit", signed("pid=1:time=" + T + ":argv=bnZpbQ==:x=" + long), docToken, docNow, Ignored, 0},
		// covers: OSC7577-MAC-003
		{"2048-byte sequence", fill, docToken, docNow, Accepted, 1},
		// covers: OSC7577-TOKEN-001
		{"empty token", signed("pid=1:time=" + T + ":clear=1"), "", docNow, Ignored, 0},
		// covers: OSC7577-TOKEN-001
		{"short token", Sign([]byte("pid=1:time="+T+":clear=1"), "short"), "short", docNow, Ignored, 0},
		// covers: OSC7577-TIME-001
		{"stale time", signed("pid=74877:time=1000000000:argv=bnZpbQ=="), docToken, docNow, Ignored, 0},
		// covers: OSC7577-TIME-001
		{"no time", signed("pid=74877:argv=bnZpbQ=="), docToken, docNow, Ignored, 0},
		// covers: OSC7577-TIME-001
		{"60s past ok", signed("pid=1:time=" + T + ":clear=1"), docToken, docNow.Add(60 * time.Second), Accepted, 1},
		// covers: OSC7577-TIME-001
		{"61s past", signed("pid=1:time=" + T + ":clear=1"), docToken, docNow.Add(61 * time.Second), Ignored, 0},
		// covers: OSC7577-TIME-001
		{"60s future ok", signed("pid=1:time=" + T + ":clear=1"), docToken, docNow.Add(-60 * time.Second), Accepted, 1},
		// covers: OSC7577-TIME-001
		{"61s future", signed("pid=1:time=" + T + ":clear=1"), docToken, docNow.Add(-61 * time.Second), Ignored, 0},
		// covers: OSC7577-TIME-001
		{"time overflow", signed("pid=1:time=99999999999999999999:clear=1"), docToken, docNow, Ignored, 0},
		// covers: OSC7577-TIME-001
		{"time malformed", signed("pid=1:time=0" + T + ":clear=1"), docToken, docNow, Ignored, 0},
		// covers: OSC7577-RECORD-006
		{"64 argv", signed("pid=1:time=" + T + ":argv=" + manyArgs(MinArgv)), docToken, docNow, Accepted, 1},
		// covers: OSC7577-RECORD-006
		{"MaxArgv argv", signed("pid=1:time=" + T + ":argv=" + manyArgs(MaxArgv)), docToken, docNow, Accepted, 1},
		// covers: OSC7577-RECORD-006
		{"too many argv", signed("pid=1:time=" + T + ":argv=" + manyArgs(MaxArgv+1)), docToken, docNow, Rejected, 1},
		// covers: OSC7577-SEC-001
		{"raw text without mac", []byte("pid=1:time=" + T + ":argv=" + b64("rm")), docToken, docNow, Ignored, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, o := Verify(c.body, c.tok, c.now)
			if o != c.want {
				t.Fatalf("outcome %v (%q), want %v", o, r.Reason, c.want)
			}
			if r.Pid != c.pid {
				t.Fatalf("pid %d, want %d", r.Pid, c.pid)
			}
			if o != Accepted && r.Reason == "" {
				t.Fatalf("no reason for %v", o)
			}
			if o != Accepted && (r.Argv != nil || r.Clear || r.Cwd != "") {
				t.Fatalf("non-accepted report carries content: %+v", r)
			}
		})
	}
}

// covers: OSC7577-MAC-002
func TestMacCheckedBeforeDecoding(t *testing.T) {
	// A body that would be rejected if decoded is only ignored when the mac
	// is wrong: nothing is decoded and no owner is reported.
	body := []byte("pid=5:time=1795543200:argv=!!!:mac=" + strings.Repeat("a", 64))
	r, o := Verify(body, docToken, docNow)
	if o != Ignored || r.Pid != 0 || r.Time != 0 {
		t.Fatalf("got %v %+v", o, r)
	}
}

func TestOutcomeString(t *testing.T) {
	// covers: OSC7577-RECORD-001
	for o, s := range map[Outcome]string{Ignored: "ignored", Rejected: "rejected", Accepted: "accepted", 9: "Outcome(9)"} {
		if o.String() != s {
			t.Errorf("%d: %q", o, o.String())
		}
	}
	if Outcome(0) != Ignored {
		t.Fatal("zero Outcome must be Ignored")
	}
}
