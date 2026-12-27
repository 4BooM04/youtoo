//go:build !linux

package vpn

import (
	"context"
	"os/exec"
)

func applyCredentials(_ *exec.Cmd, _, _ uint32) error {
	return nil
}

func ensureSlotProvisioned(_ context.Context, _ Slot) error {
	return nil
}
