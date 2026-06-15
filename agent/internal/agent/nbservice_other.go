//go:build !windows

package agent

// hardenNetbirdService is a Windows-only operation (sc.exe). No-op elsewhere so
// the agent stays buildable/testable on Linux/macOS.
func (a *Agent) hardenNetbirdService() {}
