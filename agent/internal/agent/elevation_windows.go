//go:build windows

package agent

import (
	"os"
	"syscall"
	"unsafe"
)

// IsElevated reports whether the current process is running with an elevated
// (Administrator) token. It checks the process token's elevation flag, which is
// the authoritative signal on UAC-enabled Windows.
func IsElevated() bool {
	var token syscall.Token
	proc, err := syscall.GetCurrentProcess()
	if err != nil {
		return false
	}
	if err := syscall.OpenProcessToken(proc, syscall.TOKEN_QUERY, &token); err != nil {
		return false
	}
	defer token.Close()

	type tokenElevation struct{ TokenIsElevated uint32 }
	var elev tokenElevation
	var outLen uint32
	// TokenElevation = 20
	const tokenElevationClass = 20
	r, _, _ := procGetTokenInformation.Call(
		uintptr(token),
		uintptr(tokenElevationClass),
		uintptr(unsafe.Pointer(&elev)),
		uintptr(unsafe.Sizeof(elev)),
		uintptr(unsafe.Pointer(&outLen)),
	)
	if r == 0 {
		return false
	}
	return elev.TokenIsElevated != 0
}

var (
	modshell32              = syscall.NewLazyDLL("shell32.dll")
	procShellExecuteW       = modshell32.NewProc("ShellExecuteW")
	modadvapi32             = syscall.NewLazyDLL("advapi32.dll")
	procGetTokenInformation = modadvapi32.NewProc("GetTokenInformation")
)

// EnsureElevated guarantees the process runs as Administrator. If it is already
// elevated it returns false (caller continues normally). If NOT elevated, it
// re-launches the SAME executable with the SAME arguments via the UAC "runas"
// verb (triggering the elevation prompt) and returns true so the caller should
// exit immediately — the elevated copy takes over.
//
// This is a runtime belt-and-suspenders on top of the manifest's
// requireAdministrator: the manifest forces UAC for normal launches, and this
// guarantees elevation even on code paths or builds where the manifest might not
// apply (e.g. a stripped resource). Installing the service, writing to
// ProgramData, configuring SSH/firewall, and joining NetBird all require admin —
// without it the install silently half-completes.
func EnsureElevated() (relaunched bool) {
	if IsElevated() {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	verbPtr, _ := syscall.UTF16PtrFromString("runas")
	exePtr, _ := syscall.UTF16PtrFromString(exe)

	// Re-pass original args (skip arg[0] = program name).
	args := ""
	for i, a := range os.Args[1:] {
		if i > 0 {
			args += " "
		}
		args += quoteArg(a)
	}
	var argPtr *uint16
	if args != "" {
		argPtr, _ = syscall.UTF16PtrFromString(args)
	}

	const swShowNormal = 1
	ret, _, _ := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(exePtr)),
		uintptr(unsafe.Pointer(argPtr)),
		0,
		uintptr(swShowNormal),
	)
	// ShellExecuteW returns >32 on success. If the user declined UAC (ret==5,
	// ERROR_ACCESS_DENIED / SE_ERR_ACCESSDENIED), there is nothing more we can
	// do; the unelevated process will exit and the install won't proceed.
	return ret > 32
}

// quoteArg wraps an argument in quotes if it contains spaces.
func quoteArg(a string) string {
	for i := 0; i < len(a); i++ {
		if a[i] == ' ' || a[i] == '\t' {
			return "\"" + a + "\""
		}
	}
	return a
}
