// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package devicepolicy

import (
	"golang.org/x/sys/windows"
	"testing"
)

// covers: WIN-POLICY-001
func TestWindowsPolicyTrust(t *testing.T) {
	for _, tc := range []struct {
		sddl string
		ok   bool
	}{
		{"O:BAD:P(A;;FA;;;BA)(A;;FR;;;BU)", true},
		{"O:SYD:P(A;;FA;;;SY)(A;;FA;;;WD)", false},
		{"O:BUD:P(A;;FA;;;SY)", false},
		{"O:BAD:P(A;;FW;;;BU)", false},
		{"O:SYD:P(A;;KR;;;BU)", true},
	} {
		sd, err := windows.SecurityDescriptorFromString(tc.sddl)
		if err != nil {
			t.Fatal(err)
		}
		if ok := trustedSD(sd, windows.SE_FILE_OBJECT) == nil; ok != tc.ok {
			t.Errorf("%s = %v", tc.sddl, ok)
		}
		if ok := trustedSD(sd, windows.SE_REGISTRY_KEY) == nil; ok != tc.ok {
			t.Errorf("registry %s = %v", tc.sddl, ok)
		}
	}
	if r := Read("1.0"); len(r.Stores) != 2 {
		t.Fatalf("expected file and registry, got %d", len(r.Stores))
	}
}
