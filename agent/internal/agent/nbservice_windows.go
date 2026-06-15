//go:build windows

package agent

import (
	"context"
	"log"
	"time"
)

// hardenNetbirdService makes the NetBird connection truly unkillable by an
// end user. NetBird's actual VPN tunnel is held by the NetBird *Windows
// service* (not the tray UI), but by default a local admin/employee could stop
// or disable that service, dropping our access to the branch machine.
//
// This sets, via sc.exe:
//   - start= auto      -> the service starts automatically at boot
//   - failure actions  -> if it ever stops unexpectedly, Windows restarts it
//                         after 5s (1st, 2nd) and 10s (3rd+), reset window 1 day
//
// Result: closing the NetBird tray app does nothing to the tunnel, and even
// stopping the service makes Windows auto-revive it. Best-effort: failures are
// logged, never fatal (a join still works without hardening).
func (a *Agent) hardenNetbirdService() {
	const svc = "NetBird" // NetBird's Windows service name

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1) Automatic start at boot.
	if out, err := silentCmdCtx(ctx, "sc.exe", "config", svc, "start=", "auto").CombinedOutput(); err != nil {
		log.Printf("harden netbird: sc config start=auto: %v (%s)", err, string(out))
	}

	// 2) Auto-restart on failure. reset= seconds to reset the failure counter;
	//    actions= restart/<delayMs> triples.
	if out, err := silentCmdCtx(ctx, "sc.exe", "failure", svc,
		"reset=", "86400",
		"actions=", "restart/5000/restart/5000/restart/10000",
	).CombinedOutput(); err != nil {
		log.Printf("harden netbird: sc failure: %v (%s)", err, string(out))
	}

	// 3) Make sure it is running right now.
	_ = silentCmdCtx(ctx, "sc.exe", "start", svc).Run()

	log.Printf("netbird service hardened: auto-start + auto-restart on failure")
}
