// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package darwinproc

import (
	"os"
	"os/exec"
	"testing"
	"unsafe"
)

// covers: TERM-DEMAND-001
func TestInheritedPolicy(t *testing.T) {
	const key = "NEMO_TEST_PROCESS"
	run := func(step string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestInheritedPolicy$")
		cmd.Env = append(os.Environ(), key+"="+step)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", step, err, b)
		}
	}
	switch os.Getenv(key) {
	case "parent":
		if err := materialize(1); err != nil {
			t.Fatal(err)
		}
		run("off")
		if err := EnableDownloads(); err != nil {
			t.Fatal(err)
		}
		run("on")
	case "off", "on":
		var get func(int32, int32) int32
		if e := lookup("getiopolicy_np", &get); e != nil {
			t.Fatal(e)
		}
		want := int32(1)
		if os.Getenv(key) == "on" {
			want = 2
		}
		if got := get(3, 0); got != want {
			t.Fatalf("materialize=%d, want %d", got, want)
		}
	default:
		run("parent")
	}
}

// covers: TERM-DEMAND-001, SRV-DIAG-001
func TestProcessAccounting(t *testing.T) {
	if unsafe.Sizeof(taskInfo{}) != 96 || unsafe.Sizeof(usageInfoV4{}) != 296 {
		t.Fatal("incorrect Darwin ABI sizes")
	}
	st := Current()
	if st.Threads <= 0 || st.Virtual < st.Resident || st.Resident == 0 || st.Footprint == 0 || st.Peak < st.Footprint {
		t.Fatalf("unexpected measurements %+v", st)
	}
}
