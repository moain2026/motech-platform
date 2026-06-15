//go:build !windows

package agent

// IsElevated is a no-op on non-Windows (the agent targets Windows clients).
func IsElevated() bool { return true }

// EnsureElevated is a no-op on non-Windows; nothing to relaunch.
func EnsureElevated() (relaunched bool) { return false }
