//go:build !windows

package agent

import "fmt"

// verifyAndApplyUpdate is Windows-only (Authenticode + exe self-replace). On
// other platforms it is a no-op error so the dev/test build never tries to
// swap itself.
func (a *Agent) verifyAndApplyUpdate(staged, version string) error {
	return fmt.Errorf("self-update only supported on windows (staged %s for %s)", staged, version)
}

// ApplyUpdateSwap is a no-op outside Windows.
func ApplyUpdateSwap(parentPID int, target, staged string) {}
