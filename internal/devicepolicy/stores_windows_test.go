// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package devicepolicy

import (
	"testing"

	"golang.org/x/sys/windows"
)

// covers: WIN-POLICY-001
func TestWindowsPolicyTrust(t *testing.T) {
	for _, tc := range []struct {
		sddl           string
		file, registry bool
	}{
		{"O:BAD:P(A;;FA;;;BA)(A;;FR;;;BU)", true, true},
		{"O:SYD:P(A;;FA;;;SY)(A;;FA;;;WD)", false, false},
		{"O:BUD:P(A;;FA;;;SY)", false, false},
		{"O:BAD:P(A;;FW;;;BU)", false, false},
		// KEY_READ includes 0x10, FILE_WRITE_EA when applied to a file.
		{"O:SYD:P(A;;KR;;;BU)", false, true},
	} {
		sd, err := windows.SecurityDescriptorFromString(tc.sddl)
		if err != nil {
			t.Fatal(err)
		}
		if ok := trustedSD(sd, windows.SE_FILE_OBJECT) == nil; ok != tc.file {
			t.Errorf("%s = %v", tc.sddl, ok)
		}
		if ok := trustedSD(sd, windows.SE_REGISTRY_KEY) == nil; ok != tc.registry {
			t.Errorf("registry %s = %v", tc.sddl, ok)
		}
	}
	if r := Read("1.0"); len(r.Stores) != 2 {
		t.Fatalf("expected file and registry, got %d", len(r.Stores))
	}
}
