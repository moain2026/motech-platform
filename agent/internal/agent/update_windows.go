//go:build windows

package agent

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// verifyAndApplyUpdate (Windows): verifies the staged exe's Authenticode
// signature chains to the Al-Abbasi code-signing identity, then launches it as a
// swap helper and exits the current process so the file can be replaced.
func (a *Agent) verifyAndApplyUpdate(staged, version string) error {
	if err := verifyAuthenticode(staged); err != nil {
		return fmt.Errorf("authenticode verify failed: %w", err)
	}
	target := stableExePath()
	if target == "" {
		return fmt.Errorf("no stable target path")
	}
	self := os.Getpid()
	log.Printf("update: launching swap helper (pid=%d target=%s)", self, target)

	// Spawn the NEW (verified) exe as the updater. Running the new binary means
	// the swap logic is always the latest code.
	cmd := silentCmd(staged,
		"--apply-update",
		"--parent-pid", strconv.Itoa(self),
		"--target", target,
		"--staged", staged,
	)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("spawn helper: %w", err)
	}
	// Exit so the helper can replace the (now-unlocked) PE image. Process exit
	// releases the Global\MotechConnectAgent mutex automatically (the OS closes
	// the handle), so the freshly-installed agent can acquire it on restart.
	log.Printf("update: helper started; exiting to allow swap")
	os.Exit(0)
	return nil // unreachable
}

// verifyAuthenticode runs PowerShell Get-AuthenticodeSignature and requires a
// Valid status AND the signer subject to contain "Al-Abbasi". This rejects
// unsigned binaries and binaries signed by anyone else. (We rely on the branch
// having imported the Al-Abbasi Root CA into Trusted Root + Trusted Publisher,
// per signing/README.md — same trust the original install required.)
func verifyAuthenticode(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ps := `$ErrorActionPreference='Stop';` +
		`$s=Get-AuthenticodeSignature -LiteralPath '` + path + `';` +
		`Write-Output ($s.Status.ToString()+'|'+$s.SignerCertificate.Subject)`
	out, err := silentCmdCtx(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", ps).CombinedOutput()
	if err != nil {
		return fmt.Errorf("authenticode check error: %v (%s)", err, string(out))
	}
	res := strings.TrimSpace(string(out))
	parts := strings.SplitN(res, "|", 2)
	status := parts[0]
	subject := ""
	if len(parts) > 1 {
		subject = parts[1]
	}
	if status != "Valid" {
		return fmt.Errorf("signature status=%q (must be Valid)", status)
	}
	if !strings.Contains(subject, "Al-Abbasi") {
		return fmt.Errorf("unexpected signer subject: %q", subject)
	}
	return nil
}

// ApplyUpdateSwap is the helper entry point (invoked with --apply-update). It
// waits for the old process to exit, backs up the current target, atomically
// replaces it with the staged exe, restarts the scheduled task, and verifies the
// new agent comes up — rolling back from backup on failure.
func ApplyUpdateSwap(parentPID int, target, staged string) {
	logUpd := func(f string, a ...any) { log.Printf("apply-update: "+f, a...) }
	logUpd("start parent=%d target=%s staged=%s", parentPID, target, staged)

	// 1) Wait for the parent (old agent) to exit so the PE is unlocked.
	waitForPidExit(parentPID, 30*time.Second)
	// Belt-and-suspenders: kill any other lingering agent processes.
	stopRunningAgent()
	time.Sleep(1 * time.Second)

	backup := target + ".bak"
	_ = os.Remove(backup)

	// 2) Backup the current target (rollback source).
	if _, err := os.Stat(target); err == nil {
		if err := os.Rename(target, backup); err != nil {
			logUpd("backup rename failed: %v — aborting (left current in place)", err)
			return
		}
	}
	// 3) Move staged -> target (same volume = atomic rename).
	if err := os.Rename(staged, target); err != nil {
		logUpd("install rename failed: %v — rolling back", err)
		_ = os.Rename(backup, target)
		return
	}
	// 4) Re-register + run the scheduled task so the new version starts.
	if err := installScheduledTask(target); err != nil {
		logUpd("re-register task failed: %v", err)
	}
	runScheduledTaskNow()

	// 5) Verify the new agent actually launches (a process appears) within 60s.
	if !waitForAgentProcess(60 * time.Second) {
		logUpd("new agent did not start — ROLLING BACK")
		stopRunningAgent()
		_ = os.Remove(target)
		if err := os.Rename(backup, target); err != nil {
			logUpd("rollback failed: %v", err)
			return
		}
		_ = installScheduledTask(target)
		runScheduledTaskNow()
		return
	}
	// 6) Success — keep the backup one cycle (cheap safety), then it's fine to
	// leave it; the next update overwrites it. Clean the staged dir.
	logUpd("update applied successfully; new agent is running")
	_ = os.Remove(backup)
}

// waitForPidExit blocks until the given PID is gone or timeout elapses.
func waitForPidExit(pid int, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		// tasklist filter; if the PID is absent the agent has exited.
		out, _ := silentCmd("tasklist", "/FI", "PID eq "+strconv.Itoa(pid), "/NH").CombinedOutput()
		if !strings.Contains(string(out), strconv.Itoa(pid)) {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// waitForAgentProcess returns true if a motech-connect process is running.
func waitForAgentProcess(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		out, _ := silentCmd("tasklist", "/FI", "IMAGENAME eq motech-connect.exe", "/NH").CombinedOutput()
		if strings.Contains(strings.ToLower(string(out)), "motech-connect.exe") {
			return true
		}
		time.Sleep(2 * time.Second)
	}
	return false
}

// runScheduledTaskNow triggers the scheduled task immediately.
func runScheduledTaskNow() {
	_ = silentCmd("schtasks", "/Run", "/TN", taskName).Run()
}

// exec import kept for parity with other files that may use it.
var _ = exec.Command
