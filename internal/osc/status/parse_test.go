// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package status

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

type parseCase struct {
	name string
	in   string
	want Report
	err  error
}

func runParseCases(t *testing.T, cases []parseCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse([]byte(tc.in))
			if tc.err != nil {
				if !errors.Is(err, tc.err) {
					t.Fatalf("Parse(%q) err = %v, want %v", tc.in, err, tc.err)
				}
				if got != (Report{}) {
					t.Fatalf("Parse(%q) returned non-zero report %+v with error", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse(%q) err = %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("Parse(%q)\n got %+v\nwant %+v", tc.in, got, tc.want)
			}
		})
	}
}

// TestParseSpecVectors uses the byte-exact examples from the spec.
func TestParseSpecVectors(t *testing.T) {
	runParseCases(t, []parseCase{
		// covers: OSC7501-KEYS-003, OSC7501-KEYS-005, OSC7501-KEYS-006, OSC7501-TEXT-001
		{"terraform", "state=blocked:kind=permission:app=terraform:msg=QXBwbHkgMyB0byBhZGQsIDEgdG8gY2hhbmdlLCAwIHRvIGRlc3Ryb3k/",
			Report{State: StateBlocked, Kind: KindPermission, App: "terraform", Msg: "Apply 3 to add, 1 to change, 0 to destroy?", HasMsg: true}, nil},
		// covers: OSC7501-KEYS-001, OSC7501-KEYS-006
		{"brew working", "state=working:app=brew:msg=SW5zdGFsbGluZyB1cGRhdGVz",
			Report{State: StateWorking, App: "brew", Msg: "Installing updates", HasMsg: true}, nil},
		// covers: OSC7501-KEYS-003
		{"brew blocked", "state=blocked:kind=auth:app=brew:msg=UGFzc3dvcmQgcmVxdWlyZWQgdG8gaW5zdGFsbCB1cGRhdGVz",
			Report{State: StateBlocked, Kind: KindAuth, App: "brew", Msg: "Password required to install updates", HasMsg: true}, nil},
		// covers: OSC7501-TEXT-001
		{"brew done", "state=done:app=brew:msg=VXBncmFkZWQgMTIgcGFja2FnZXM=",
			Report{State: StateDone, App: "brew", Msg: "Upgraded 12 packages", HasMsg: true}, nil},
		// covers: OSC7501-KEYS-001
		{"deploy working", "state=working:app=deploy:msg=RGVwbG95aW5nIHYyLjQuMQ==",
			Report{State: StateWorking, App: "deploy", Msg: "Deploying v2.4.1", HasMsg: true}, nil},
		// covers: OSC7501-KEYS-002, OSC7501-KEYS-004, OSC7501-KEYS-006
		{"us-east", "state=working:id=us-east:title=VVMgRWFzdA==:progress=40:msg=UHVzaGluZyBpbWFnZQ==",
			Report{State: StateWorking, ID: "us-east", Title: "US East", HasTitle: true, Progress: 40, HasProgress: true, Msg: "Pushing image", HasMsg: true}, nil},
		// covers: OSC7501-KEYS-002, OSC7501-KEYS-003
		{"eu-west", "state=blocked:kind=permission:id=eu-west:title=RVUgV2VzdA==:msg=QXBwcm92ZSBkZXBsb3kgdG8gZXUtd2VzdCAocHJvZHVjdGlvbik/",
			Report{State: StateBlocked, Kind: KindPermission, ID: "eu-west", Title: "EU West", HasTitle: true, Msg: "Approve deploy to eu-west (production)?", HasMsg: true}, nil},
		// covers: OSC7501-KEYS-001
		{"us-east done", "state=done:id=us-east:title=VVMgRWFzdA==:msg=SGVhbHRoeQ==",
			Report{State: StateDone, ID: "us-east", Title: "US East", HasTitle: true, Msg: "Healthy", HasMsg: true}, nil},
		// covers: OSC7501-KEYS-001
		{"clear id", "state=clear:id=us-east", Report{State: StateClear, ID: "us-east"}, nil},
		// covers: OSC7501-KEYS-001
		{"deploy done", "state=done:app=deploy:msg=RGVwbG95ZWQgdG8gMyByZWdpb25z",
			Report{State: StateDone, App: "deploy", Msg: "Deployed to 3 regions", HasMsg: true}, nil},
	})
}

func TestParsePairs(t *testing.T) {
	runParseCases(t, []parseCase{
		// covers: OSC7501-PARSE-002
		{"whitespace trimmed", " state = working : app = make ", Report{State: StateWorking, App: "make"}, nil},
		// covers: OSC7501-PARSE-002
		{"only space is trimmed", "\tstate=idle\r", Report{}, ErrNoState},
		// covers: OSC7501-PARSE-002
		{"tab in value is malformed", "state=idle:app=a\tb", Report{State: StateIdle}, nil},
		// covers: OSC7501-PARSE-002
		{"no-break space not trimmed", "state=idle:app=\u00a0ab", Report{State: StateIdle}, nil},
		// covers: OSC7501-PARSE-002
		{"split at first equals", "state=done:msg=SGk=", Report{State: StateDone, Msg: "Hi", HasMsg: true}, nil},
		// covers: OSC7501-PARSE-003
		{"malformed pairs skipped", "state=done:garbage:Bad=1:app=x y", Report{State: StateDone}, nil},
		// covers: OSC7501-PARSE-003
		{"empty key skipped", "=x:state=idle", Report{State: StateIdle}, nil},
		// covers: OSC7501-PARSE-003
		{"empty fields skipped", "::state=idle::", Report{State: StateIdle}, nil},
		// covers: OSC7501-PARSE-003
		{"bad value byte skips pair", "state=idle:app=a;b", Report{State: StateIdle}, nil},
		// covers: OSC7501-PARSE-003
		{"bad value byte in state skips it", "state=idle:state=done!", Report{State: StateIdle}, nil},
		// covers: OSC7501-PARSE-003
		{"key with digit skipped", "state=idle:app2=x", Report{State: StateIdle}, nil},
		// covers: OSC7501-PARSE-003, OSC7501-LIMIT-002
		{"long key with other bytes discards", "state=idle:ABCDEFGHIJKLMNOPQRSTUVWXYZ=1", Report{}, ErrLimit},
		// covers: OSC7501-PARSE-003, OSC7501-LIMIT-002
		{"long key with space discards", "state=idle:abcdefgh ijklmnop=1", Report{}, ErrLimit},
		// covers: OSC7501-PARSE-003, OSC7501-LIMIT-002
		{"long key without = skipped", "state=idle:abcdefghijklmnopq", Report{State: StateIdle}, nil},
		// covers: OSC7501-PARSE-003, OSC7501-LIMIT-002
		{"key length after trimming", "state=idle:  abcdefghijklmnop  =1", Report{State: StateIdle}, nil},
		// covers: OSC7501-PARSE-003, OSC7501-LIMIT-005
		{"long app with space discards", "state=idle:app=x:app=a " + strings.Repeat("a", 31), Report{}, ErrLimit},
		// covers: OSC7501-PARSE-003
		{"app with space skipped", "state=idle:app=x:app=a " + strings.Repeat("a", 30), Report{State: StateIdle, App: "x"}, nil},
		// covers: OSC7501-PARSE-003, OSC7501-LIMIT-004
		{"long title with space discards", "state=idle:title=QQ==:title=Q " + strings.Repeat("Q", 255), Report{}, ErrLimit},
		// covers: OSC7501-PARSE-003, OSC7501-KEYS-002
		{"id with space ignores", "state=idle:id=a b", Report{}, ErrInvalidID},
		// covers: OSC7501-PARSE-003, OSC7501-LIMIT-002
		{"long valid key with bad value discards", "state=idle:abcdefghijklmnopq=!", Report{}, ErrLimit},
		// covers: OSC7501-PARSE-003
		{"high bytes skip pair", "state=idle:app=\xff\xfe", Report{State: StateIdle}, nil},
		// covers: OSC7501-PARSE-004
		{"unknown key ignored", "state=idle:future=1,2,3", Report{State: StateIdle}, nil},
		// covers: OSC7501-PARSE-004
		{"unknown key with odd value", "state=idle:x=", Report{State: StateIdle}, nil},
		// covers: OSC7501-PARSE-005
		{"last value wins", "state=working:state=done", Report{State: StateDone}, nil},
		// covers: OSC7501-PARSE-005
		{"last app wins", "state=idle:app=a:app=b", Report{State: StateIdle, App: "b"}, nil},
		// covers: OSC7501-PARSE-005
		{"malformed repeat keeps earlier", "state=idle:app=a:app=b c", Report{State: StateIdle, App: "a"}, nil},
		// covers: OSC7501-PARSE-005
		{"overridden bad msg not validated", "state=idle:msg=!!!:msg=SGk", Report{State: StateIdle, Msg: "Hi", HasMsg: true}, nil},
		// covers: OSC7501-PARSE-005
		{"overridden valid msg replaced by bad", "state=idle:msg=SGk:msg=S", Report{}, ErrBase64},
		// covers: OSC7501-PARSE-005
		{"overridden bad title not validated", "state=idle:title=YQli:title=QQ==", Report{State: StateIdle, Title: "A", HasTitle: true}, nil},
		// covers: OSC7501-PARSE-005, OSC7501-LIMIT-003
		{"overridden long msg still discards", "state=idle:msg=" + strings.Repeat("Q", MaxMsgEncoded+1) + ":msg=SGk=", Report{}, ErrLimit},
		// covers: OSC7501-PARSE-005, OSC7501-LIMIT-003
		{"overridden msg decoding too long is fine", "state=idle:msg=" + strings.Repeat("QUFB", MaxMsgEncoded/4) + ":msg=SGk=", Report{State: StateIdle, Msg: "Hi", HasMsg: true}, nil},
		// covers: OSC7501-PARSE-005, OSC7501-LIMIT-005
		{"overridden long app still discards", "state=idle:app=" + strings.Repeat("a", 33) + ":app=x", Report{}, ErrLimit},
		// covers: OSC7501-PARSE-005, OSC7501-KEYS-002
		{"overridden bad id still ignores", "state=idle:id=a,b:id=c", Report{}, ErrInvalidID},
		// covers: OSC7501-PARSE-005, OSC7501-KEYS-002
		{"later bad id ignores", "state=idle:id=c:id=a,b", Report{}, ErrInvalidID},
		// covers: OSC7501-PARSE-005, OSC7501-KEYS-002
		{"last id wins", "state=idle:id=c:id=d", Report{State: StateIdle, ID: "d"}, nil},
		// covers: OSC7501-PARSE-005
		{"overridden bad state", "state=bogus:state=done", Report{State: StateDone}, nil},
		// covers: OSC7501-PARSE-005
		{"bad last progress", "state=working:progress=50:progress=abc", Report{State: StateWorking}, nil},
		// covers: OSC7501-PARSE-005
		{"malformed last progress skipped", "state=working:progress=50:progress=a b", Report{State: StateWorking, Progress: 50, HasProgress: true}, nil},
	})
}

func TestParseKeys(t *testing.T) {
	runParseCases(t, []parseCase{
		// covers: OSC7501-KEYS-001
		{"idle", "state=idle", Report{State: StateIdle}, nil},
		// covers: OSC7501-KEYS-001
		{"error", "state=error", Report{State: StateError}, nil},
		// covers: OSC7501-KEYS-001
		{"clear root", "state=clear", Report{State: StateClear}, nil},
		// covers: OSC7501-KEYS-001
		{"no state", "app=x", Report{}, ErrNoState},
		// covers: OSC7501-KEYS-001
		{"empty payload", "", Report{}, ErrNoState},
		// covers: OSC7501-KEYS-001
		{"unknown state", "state=sleeping", Report{}, ErrUnknownState},
		// covers: OSC7501-KEYS-001
		{"empty state", "state=", Report{}, ErrUnknownState},
		// covers: OSC7501-KEYS-001
		{"uppercase state", "state=Done", Report{}, ErrUnknownState},
		// covers: OSC7501-KEYS-001
		{"unknown state not idle", "state=idle:state=paused", Report{}, ErrUnknownState},

		// covers: OSC7501-KEYS-002
		{"nested id", "state=idle:id=build/test", Report{State: StateIdle, ID: "build/test"}, nil},
		// covers: OSC7501-KEYS-002
		{"id charset", "state=idle:id=A-z_0.9+", Report{State: StateIdle, ID: "A-z_0.9+"}, nil},
		// covers: OSC7501-KEYS-002
		{"empty id", "state=idle:id=", Report{}, ErrInvalidID},
		// covers: OSC7501-KEYS-002
		{"whitespace id", "state=idle:id= ", Report{}, ErrInvalidID},
		// covers: OSC7501-KEYS-002
		{"empty segment", "state=idle:id=a//b", Report{}, ErrInvalidID},
		// covers: OSC7501-KEYS-002
		{"leading slash", "state=idle:id=/a", Report{}, ErrInvalidID},
		// covers: OSC7501-KEYS-002
		{"trailing slash", "state=idle:id=a/", Report{}, ErrInvalidID},
		// covers: OSC7501-KEYS-002
		{"comma in id", "state=idle:id=a,b", Report{}, ErrInvalidID},
		// covers: OSC7501-KEYS-002
		{"equals in id", "state=idle:id=a=b", Report{}, ErrInvalidID},
		// covers: OSC7501-KEYS-002
		{"invalid id on clear", "state=clear:id=a//b", Report{}, ErrInvalidID},

		// covers: OSC7501-KEYS-003
		{"kind question", "state=blocked:kind=question", Report{State: StateBlocked, Kind: KindQuestion}, nil},
		// covers: OSC7501-KEYS-003
		{"kind unknown absent", "state=blocked:kind=coffee", Report{State: StateBlocked}, nil},
		// covers: OSC7501-KEYS-003
		{"kind dropped on working", "state=working:kind=auth", Report{State: StateWorking}, nil},
		// covers: OSC7501-KEYS-003
		{"kind dropped on done", "state=done:kind=permission", Report{State: StateDone}, nil},

		// covers: OSC7501-KEYS-004
		{"progress 0", "state=working:progress=0", Report{State: StateWorking, HasProgress: true}, nil},
		// covers: OSC7501-KEYS-004
		{"progress 100", "state=blocked:progress=100", Report{State: StateBlocked, Progress: 100, HasProgress: true}, nil},
		// covers: OSC7501-KEYS-004
		{"progress leading zeros", "state=working:progress=007", Report{State: StateWorking, Progress: 7, HasProgress: true}, nil},
		// covers: OSC7501-KEYS-004
		{"progress 101", "state=working:progress=101", Report{State: StateWorking}, nil},
		// covers: OSC7501-KEYS-004
		{"progress negative", "state=working:progress=-1", Report{State: StateWorking}, nil},
		// covers: OSC7501-KEYS-004
		{"progress plus", "state=working:progress=+5", Report{State: StateWorking}, nil},
		// covers: OSC7501-KEYS-004
		{"progress fraction", "state=working:progress=4.5", Report{State: StateWorking}, nil},
		// covers: OSC7501-KEYS-004
		{"progress exponent", "state=working:progress=1e2", Report{State: StateWorking}, nil},
		// covers: OSC7501-KEYS-004
		{"progress empty", "state=working:progress=", Report{State: StateWorking}, nil},
		// covers: OSC7501-KEYS-004
		{"progress huge", "state=working:progress=99999999999999999999999", Report{State: StateWorking}, nil},
		// covers: OSC7501-KEYS-004
		{"progress many leading zeros", "state=working:progress=00000000000000000040", Report{State: StateWorking, Progress: 40, HasProgress: true}, nil},
		// covers: OSC7501-KEYS-004
		{"progress hex", "state=working:progress=0x10", Report{State: StateWorking}, nil},
		// covers: OSC7501-KEYS-004
		{"progress dropped on idle", "state=idle:progress=50", Report{State: StateIdle}, nil},

		// covers: OSC7501-KEYS-005
		{"app charset", "state=idle:app=claude-code", Report{State: StateIdle, App: "claude-code"}, nil},
		// covers: OSC7501-KEYS-005
		{"app empty absent", "state=idle:app=", Report{State: StateIdle}, nil},
		// covers: OSC7501-KEYS-005
		{"app slash absent", "state=idle:app=a/b", Report{State: StateIdle}, nil},
		// covers: OSC7501-KEYS-005
		{"app comma absent", "state=idle:app=a,b", Report{State: StateIdle}, nil},

		// covers: OSC7501-KEYS-006
		{"title on clear validated", "state=clear:title=S", Report{}, ErrBase64},
		// covers: OSC7501-KEYS-006
		{"title kept on idle", "state=idle:title=" + b64("ü title"), Report{State: StateIdle, Title: "ü title", HasTitle: true}, nil},
	})
}

func TestParseText(t *testing.T) {
	runParseCases(t, []parseCase{
		// covers: OSC7501-TEXT-001
		{"padded", "state=idle:msg=SGk=", Report{State: StateIdle, Msg: "Hi", HasMsg: true}, nil},
		// covers: OSC7501-TEXT-001
		{"unpadded", "state=idle:msg=SGk", Report{State: StateIdle, Msg: "Hi", HasMsg: true}, nil},
		// covers: OSC7501-TEXT-001
		{"over-padded", "state=idle:msg=SGk==", Report{}, ErrBase64},
		// covers: OSC7501-TEXT-001
		{"single char", "state=idle:msg=S", Report{}, ErrBase64},
		// covers: OSC7501-TEXT-001
		{"url-safe dash", "state=idle:msg=SG-k", Report{}, ErrBase64},
		// covers: OSC7501-TEXT-001
		{"url-safe underscore", "state=idle:title=SG_k", Report{}, ErrBase64},
		// covers: OSC7501-TEXT-001
		{"data after padding", "state=idle:msg=SGk=SGk=", Report{}, ErrBase64},
		// covers: OSC7501-TEXT-001
		{"one byte padded", "state=idle:title=SA==", Report{State: StateIdle, Title: "H", HasTitle: true}, nil},
		// covers: OSC7501-TEXT-001
		{"one byte unpadded", "state=idle:title=SA", Report{State: StateIdle, Title: "H", HasTitle: true}, nil},
		// covers: OSC7501-TEXT-001
		{"partial padding", "state=idle:title=SA=", Report{}, ErrBase64},
		// covers: OSC7501-TEXT-001
		{"non-zero trailing bits padded", "state=idle:title=SGl=", Report{}, ErrBase64},
		// covers: OSC7501-TEXT-001
		{"non-zero trailing bits unpadded", "state=idle:title=SG", Report{}, ErrBase64},
		// covers: OSC7501-TEXT-001
		{"lone padding", "state=idle:title==", Report{}, ErrBase64},
		// covers: OSC7501-TEXT-001
		{"comma in base64", "state=idle:msg=SG,k", Report{}, ErrBase64},
		// covers: OSC7501-TEXT-001
		{"bad base64 discards whole report", "state=done:id=x:app=y:msg==AAA", Report{}, ErrBase64},
		// covers: OSC7501-TEXT-002
		{"tab", "state=idle:msg=YQli", Report{}, ErrControlChar},
		// covers: OSC7501-TEXT-002
		{"newline", "state=idle:title=" + b64("a\nb"), Report{}, ErrControlChar},
		// covers: OSC7501-TEXT-002
		{"nul", "state=idle:msg=" + b64("\x00"), Report{}, ErrControlChar},
		// covers: OSC7501-TEXT-002
		{"esc", "state=idle:msg=" + b64("\x1b[31m"), Report{}, ErrControlChar},
		// covers: OSC7501-TEXT-002
		{"del", "state=idle:msg=" + b64("\x7f"), Report{}, ErrControlChar},
		// covers: OSC7501-TEXT-002
		{"c1 csi", "state=idle:msg=wps=", Report{}, ErrControlChar},
		// covers: OSC7501-TEXT-002
		{"c1 last", "state=idle:msg=" + b64("\u009f"), Report{}, ErrControlChar},
		// covers: OSC7501-TEXT-002
		{"nbsp allowed", "state=idle:msg=" + b64(" x"), Report{State: StateIdle, Msg: " x", HasMsg: true}, nil},
		// covers: OSC7501-TEXT-002
		{"markup stored verbatim", "state=idle:msg=" + b64("<b>hi</b>"), Report{State: StateIdle, Msg: "<b>hi</b>", HasMsg: true}, nil},
		// covers: OSC7501-TEXT-002
		{"invalid utf8", "state=idle:msg=/w==", Report{}, ErrInvalidUTF8},
		// covers: OSC7501-TEXT-003
		{"empty msg absent", "state=idle:msg=", Report{State: StateIdle}, nil},
		// covers: OSC7501-TEXT-003
		{"empty title absent", "state=idle:title= ", Report{State: StateIdle}, nil},
	})
}

func TestParseLimits(t *testing.T) {
	msgMax := strings.Repeat("a", MaxMsgDecoded)
	titleMax := strings.Repeat("a", MaxTitleDecoded)
	seg := strings.Repeat("s", MaxSegmentLen)
	runParseCases(t, []parseCase{
		// covers: OSC7501-LIMIT-002
		{"key 16", "state=idle:abcdefghijklmnop=1", Report{State: StateIdle}, nil},
		// covers: OSC7501-LIMIT-002
		{"key 17", "state=idle:abcdefghijklmnopq=1", Report{}, ErrLimit},
		// covers: OSC7501-LIMIT-002
		{"key 17 after trim is 16", "state=idle: abcdefghijklmnop =1", Report{State: StateIdle}, nil},
		// covers: OSC7501-LIMIT-003
		{"msg 2048 decoded", "state=idle:msg=" + b64(msgMax), Report{State: StateIdle, Msg: msgMax, HasMsg: true}, nil},
		// covers: OSC7501-LIMIT-003
		{"msg 2049 decoded", "state=idle:msg=" + b64(msgMax+"a"), Report{}, ErrLimit},
		// covers: OSC7501-LIMIT-003
		{"msg 2733 encoded", "state=idle:msg=" + strings.Repeat("A", MaxMsgEncoded+1), Report{}, ErrLimit},
		// covers: OSC7501-LIMIT-004
		{"title 192 decoded", "state=idle:title=" + b64(titleMax), Report{State: StateIdle, Title: titleMax, HasTitle: true}, nil},
		// covers: OSC7501-LIMIT-004
		{"title 193 decoded", "state=idle:title=" + b64(titleMax+"a"), Report{}, ErrLimit},
		// covers: OSC7501-LIMIT-004
		{"title 257 encoded", "state=idle:title=" + strings.Repeat("A", MaxTitleEncoded+1), Report{}, ErrLimit},
		// covers: OSC7501-LIMIT-005
		{"app 32", "state=idle:app=" + seg, Report{State: StateIdle, App: seg}, nil},
		// covers: OSC7501-LIMIT-005
		{"app 33", "state=idle:app=" + seg + "s", Report{}, ErrLimit},
		// covers: OSC7501-LIMIT-006
		{"segment 32", "state=idle:id=" + seg, Report{State: StateIdle, ID: seg}, nil},
		// covers: OSC7501-LIMIT-006
		{"segment 33", "state=idle:id=" + seg + "s", Report{}, ErrLimit},
		// covers: OSC7501-LIMIT-006
		{"depth 8", "state=idle:id=a/b/c/d/e/f/g/h", Report{State: StateIdle, ID: "a/b/c/d/e/f/g/h"}, nil},
		// covers: OSC7501-LIMIT-006
		{"depth 9", "state=idle:id=a/b/c/d/e/f/g/h/i", Report{}, ErrLimit},
		// covers: OSC7501-LIMIT-006
		{"id 128", "state=idle:id=" + id128(), Report{State: StateIdle, ID: id128()}, nil},
		// covers: OSC7501-LIMIT-006
		{"id 129", "state=idle:id=" + id128() + "x", Report{}, ErrLimit},
	})
}

// id128 is a 128-byte id: three 31-byte segments and a 32-byte one, with slashes.
func id128() string {
	s := strings.Repeat("x", 31)
	return s + "/" + s + "/" + s + "/" + s + "a"
}

// TestEncodedLimitBeforeDecode checks that an over-long msg is rejected with ErrLimit
// even though its bytes would not decode.
// covers: OSC7501-LIMIT-003
func TestEncodedLimitBeforeDecode(t *testing.T) {
	in := "state=idle:msg=" + strings.Repeat("A", MaxMsgEncoded-1) + "B="
	_, err := Parse([]byte(in))
	if !errors.Is(err, ErrLimit) {
		t.Fatalf("err = %v, want ErrLimit", err)
	}
}

// covers: OSC7501-LIMIT-001
func TestPayloadLimit(t *testing.T) {
	ok := "state=idle:x=" + strings.Repeat("a", MaxPayload-len("state=idle:x="))
	if len(ok) != 4087 {
		t.Fatalf("len = %d", len(ok))
	}
	if _, err := Parse([]byte(ok)); err != nil {
		t.Fatalf("payload of %d bytes: %v", len(ok), err)
	}
	if _, err := Parse([]byte(ok + "a")); !errors.Is(err, ErrLimit) {
		t.Fatalf("payload of %d bytes: err = %v, want ErrLimit", len(ok)+1, err)
	}
}

// covers: OSC7501-LIMIT-001, OSC7501-PARSE-001
func TestSequenceLimit(t *testing.T) {
	for _, tc := range []struct {
		term Terminator
		n    int // payload length that makes the sequence exactly 4096 bytes
	}{{TermST, 4087}, {TermBEL, 4088}} {
		pfx := "state=idle:x="
		payload := pfx + strings.Repeat("a", tc.n-len(pfx))
		seq := introducer + payload + tc.term.String()
		if len(seq) != MaxSequence {
			t.Fatalf("len = %d", len(seq))
		}
		if _, term, err := ParseSequence([]byte(seq)); err != nil || term != tc.term {
			t.Fatalf("4096-byte sequence: term %v err %v", term, err)
		}
		seq = introducer + payload + "a" + tc.term.String()
		if _, _, err := ParseSequence([]byte(seq)); !errors.Is(err, ErrLimit) {
			t.Fatalf("4097-byte sequence: err = %v, want ErrLimit", err)
		}
	}
}

// covers: OSC7501-PARSE-001
func TestParseSequenceFraming(t *testing.T) {
	want := Report{State: StateWorking, App: "brew"}
	for _, tc := range []struct {
		in   string
		term Terminator
		err  error
	}{
		{"\x1b]7501;state=working:app=brew\x1b\\", TermST, nil},
		{"\x1b]7501;state=working:app=brew\x07", TermBEL, nil},
		{"\x1b]7501;state=working:app=brew", 0, ErrFraming},
		{"\x1b]7502;state=working:app=brew\x07", 0, ErrFraming},
		{"\x1b]7501state=working\x07", 0, ErrFraming},
		{"\x1b]7501;state=working\x07app=brew\x07", 0, ErrFraming},
		{"\x1b]7501;state=working\x1b:app=brew\x1b\\", 0, ErrFraming},
		{"\x9d7501;state=working:app=brew\x9c", 0, ErrFraming},
	} {
		got, term, err := ParseSequence([]byte(tc.in))
		if tc.err != nil {
			if !errors.Is(err, tc.err) {
				t.Errorf("ParseSequence(%q) err = %v, want %v", tc.in, err, tc.err)
			}
			continue
		}
		if err != nil || got != want || term != tc.term {
			t.Errorf("ParseSequence(%q) = %+v, %v, %v", tc.in, got, term, err)
		}
	}
	// The spec's intro example, ST-terminated.
	seq := "\x1b]7501;state=blocked:kind=permission:app=terraform:msg=QXBwbHkgMyB0byBhZGQsIDEgdG8gY2hhbmdlLCAwIHRvIGRlc3Ryb3k/\x1b\\"
	r, term, err := ParseSequence([]byte(seq))
	if err != nil || term != TermST || r.Msg != "Apply 3 to add, 1 to change, 0 to destroy?" {
		t.Fatalf("intro example: %+v %v %v", r, term, err)
	}
}

func TestParseQuery(t *testing.T) {
	runParseCases(t, []parseCase{
		// covers: OSC7501-QUERY-001
		{"bare", "?", Report{Query: true}, nil},
		// covers: OSC7501-QUERY-001
		{"spaced is not a query", " ? ", Report{}, ErrNoState},
		// covers: OSC7501-QUERY-001
		{"extra fields make a report", "?:state=done", Report{State: StateDone}, nil},
		// covers: OSC7501-QUERY-001
		{"trailing colon is not a query", "?:", Report{}, ErrNoState},
		// covers: OSC7501-QUERY-001
		{"not first", "state=idle:?", Report{State: StateIdle}, nil},
		// covers: OSC7501-QUERY-001
		{"double question", "??", Report{}, ErrNoState},
	})
}

// covers: OSC7501-PARSE-008
func TestCanonicalEncoding(t *testing.T) {
	r := Report{State: StateBlocked, ID: "a/b", Kind: KindAuth, Progress: 5, HasProgress: true,
		App: "x", Title: "T", HasTitle: true, Msg: "M", HasMsg: true}
	got := string(r.AppendPayload(nil))
	want := "state=blocked:id=a/b:kind=auth:progress=5:app=x:title=VA==:msg=TQ=="
	if got != want {
		t.Fatalf("payload = %q, want %q", got, want)
	}
	if q := string(Report{Query: true}.AppendPayload(nil)); q != "?" {
		t.Fatalf("query payload = %q", q)
	}
	if s := string(Report{State: StateIdle}.AppendSequence(nil, TermBEL)); s != "\x1b]7501;state=idle\x07" {
		t.Fatalf("sequence = %q", s)
	}
	back, err := Parse([]byte(got))
	if err != nil || back != r {
		t.Fatalf("round trip = %+v, %v", back, err)
	}
}

// covers: OSC7501-PARSE-007
func TestValidate(t *testing.T) {
	bad := []Report{
		{Query: true, State: StateIdle},
		{State: "nap"},
		{State: StateIdle, ID: "a//b"},
		{State: StateIdle, Kind: KindAuth},
		{State: StateBlocked, Kind: "x"},
		{State: StateIdle, Progress: 5, HasProgress: true},
		{State: StateWorking, Progress: 101, HasProgress: true},
		{State: StateWorking, Progress: 5},
		{State: StateIdle, App: "a b"},
		{State: StateIdle, Msg: "x"},
		{State: StateIdle, Msg: "a\nb", HasMsg: true},
		{State: StateIdle, Title: strings.Repeat("a", 193), HasTitle: true},
		{State: StateIdle, Title: "\xff", HasTitle: true},
	}
	for _, r := range bad {
		if err := r.Validate(); err == nil {
			t.Errorf("Validate(%+v) = nil", r)
		}
	}
}
