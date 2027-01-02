// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"

	"github.com/bbotella/NemoTerminal/internal/coreaudio"
)

func audioAccess(ctx context.Context) (bool, error) { return coreaudio.Access(ctx) }
func audioInstall(ctx context.Context, src string, restart, check bool) (string, error) {
	if check {
		return "Verified the bundled Nemo Audio driver.", coreaudio.Check(ctx, src)
	}
	changed, err := coreaudio.Install(ctx, src, restart)
	if err != nil {
		return "", err
	}
	if !changed {
		return "Nemo Audio is already installed.", nil
	}
	if !restart {
		return "Installed Nemo Audio. Reload Core Audio to activate the devices.", nil
	}
	return "Installed Nemo Audio and restarted Core Audio.", nil
}
