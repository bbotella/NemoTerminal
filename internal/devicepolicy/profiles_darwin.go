// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package devicepolicy

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"os/user"
	"path/filepath"
	"time"
)

// Read only administrator-managed preferences. The ordinary preferences
// domain can be changed by the account running the server.
func profiles() []source {
	const root = "/Library/Managed Preferences"
	const domain = "com.superlogical.rex"
	store := Store{Kind: "profile", Location: domain + ":RexDevicePolicy"}
	locations := []string{root}
	if u, err := user.Current(); err == nil && u.Username != "" && filepath.Base(u.Username) == u.Username {
		locations = append(locations, filepath.Join(root, u.Username))
	}
	var out []source
	for i, dir := range locations {
		s := readFile(filepath.Join(dir, domain+".plist"))
		if s.store.State == "absent" {
			continue
		}
		s.store = store
		s.store.Scope = []string{"machine", "user"}[i]
		if s.err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			extract := exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", "RexDevicePolicy", "raw", "-expect", "string", "-o", "-", "-")
			extract.Stdin = bytes.NewReader(s.data)
			data, err := extract.Output()
			if err != nil {
				check := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "xml1", "-o", "-", "-")
				check.Stdin = bytes.NewReader(s.data)
				xml, e := check.Output()
				cancel()
				if e == nil && !bytes.Contains(xml, []byte("<key>RexDevicePolicy</key>")) {
					continue
				}
				s.err = fmt.Errorf("cannot read the managed RexDevicePolicy string")
			} else {
				cancel()
				s.data = data
			}
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		store.State = "absent"
		return []source{{store: store}}
	}
	return out
}
