package integration

import (
	"bytes"
	"context"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/jumpserver/jumpvnc/internal/config"
	"github.com/jumpserver/jumpvnc/internal/sshgateway"
	"github.com/jumpserver/jumpvnc/internal/vnc"
)

const unlockOwner = "Operator"

// Use the real SSH subsystem and a simulated Windows console. No Windows
// credentials are required and the tests perform no operating system login.
func unlockGateway(t *testing.T, mode string, control vnc.ConsoleControl) (*ssh.Client, *sshgateway.Connections) {
	t.Helper()
	address := rfbLoginFixture(t, mode)
	dial := dialFixture(address, nil)
	var connections *sshgateway.Connections
	client, _, _ := startGatewayWithSetup(t, "disabled", func(s *sshgateway.Server) {
		connections = s.Connections
		s.SetVNCDialer(func(ctx context.Context) (vnc.Desktop, error) {
			d, err := dial(ctx)
			d.Control = control
			d.ConsoleAccount = func() string {
				if mode == "no-user" {
					return ""
				}
				return unlockOwner
			}
			return d, err
		})
	}, func(c *config.Config) {
		c.VNC.Engine = "libvncserver"
		c.VNC.ViewOnly = mode == "view-only"
		c.VNC.Compatibility.Enabled = mode == "compatibility"
		if mode == "external" {
			c.VNC.Engine = "external"
		}
	})
	return client, connections
}

func openUnlockChannel(t *testing.T, client *ssh.Client, accept func() bool) ssh.Channel {
	t.Helper()
	ch, requests, err := client.OpenChannel("session", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ch.Close() })
	go func() {
		for req := range requests {
			var owner struct{ Account string }
			if req.Type != "windows-unlock-owner@jumpvnc" || !req.WantReply ||
				ssh.Unmarshal(req.Payload, &owner) != nil || owner.Account != unlockOwner {
				t.Error("invalid console owner announcement")
				req.Reply(false, nil)
				continue
			}
			req.Reply(accept(), nil)
		}
	}()
	if ok, err := ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"vnc"})); err != nil || !ok {
		t.Fatalf("could not start VNC: %t, %v", ok, err)
	}
	return ch
}

func expectUnlockRequest(t *testing.T, channel ssh.Channel, operation string, payload []byte, want bool) {
	t.Helper()
	ok, err := channel.SendRequest("windows-"+operation+"@jumpvnc", true, payload)
	if err != nil || ok != want {
		t.Fatalf("%s response %t, want %t, err=%v", operation, ok, want, err)
	}
}

func TestUnlockRequiresWritableAuthenticatedConsole(t *testing.T) {
	for _, mode := range []string{"view-only", "compatibility", "external", "none", "rfb33", "bad-password", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			var control vnc.ConsoleControl
			if mode != "legacy" {
				control = func(context.Context, vnc.ConsoleOperation, string, []byte) bool {
					t.Error("unexpected console access")
					return true
				}
			}
			client, _ := unlockGateway(t, mode, control)
			ch := openUnlockChannel(t, client, func() bool {
				t.Error("disclosed a console account")
				return false
			})
			expectUnlockRequest(t, ch, "unlock-supported", nil, false)
			authenticateFixture(t, ch, mode)
			expectUnlockRequest(t, ch, "unlock-supported", nil, false)
			expectUnlockRequest(t, ch, "locked", nil, false)
		})
	}
}

func TestUnlockRequiresOwnerAcknowledgement(t *testing.T) {
	for _, mode := range []string{"no-user", "unsupported", "declined", "shared"} {
		t.Run(mode, func(t *testing.T) {
			client, _ := unlockGateway(t, mode, func(_ context.Context, op vnc.ConsoleOperation, _ string, _ []byte) bool {
				if op != vnc.UnlockSupported || mode == "shared" {
					t.Error("unexpected console access")
				}
				return mode != "unsupported"
			})
			var announced atomic.Bool
			ch := openUnlockChannel(t, client, func() bool {
				announced.Store(true)
				return false
			})
			authenticateFixture(t, ch, mode)
			if mode == "shared" {
				authenticateFixture(t, openDesktopChannel(t, client), mode)
			}
			check := ssh.Marshal(struct{ Account string }{unlockOwner})
			expectUnlockRequest(t, ch, "unlock-account", check, false)
			expectUnlockRequest(t, ch, "unlock-supported", nil, false)
			if announced.Load() != (mode == "declined") {
				t.Fatal("unexpected owner announcement")
			}
			expectUnlockRequest(t, ch, "unlock-account", check, false)
			expectUnlockRequest(t, ch, "locked", nil, false)
		})
	}
}

func TestUnlockAndExplicitRelock(t *testing.T) {
	for _, mode := range []string{"exclusive", "shared", "relocked", "failed"} {
		t.Run(mode, func(t *testing.T) {
			var submissions, locks atomic.Int32
			client, conns := unlockGateway(t, mode, func(ctx context.Context, op vnc.ConsoleOperation, account string, password []byte) bool {
				switch op {
				case vnc.UnlockSupported:
					return true
				case vnc.ConsoleLocked:
					return submissions.Load() == 0 || mode == "relocked"
				case vnc.UnlockAccount:
					if account != unlockOwner {
						t.Error("preflight for unannounced user")
					}
					return true
				case vnc.Unlock:
					submissions.Add(1)
					return account == unlockOwner && bytes.Equal(password, []byte(samplePassword)) && mode != "failed"
				case vnc.Lock:
					locks.Add(1)
					return account == unlockOwner && len(password) == 0
				}
				return false
			})
			var announced atomic.Int32
			ch := openUnlockChannel(t, client, func() bool {
				announced.Add(1)
				return true
			})
			expectUnlockRequest(t, ch, "unlock-supported", nil, false)
			if announced.Load() != 0 {
				t.Fatal("disclosed owner before RFB authentication")
			}
			authenticateFixture(t, ch, mode)
			expectUnlockRequest(t, ch, "unlock-supported", nil, true)
			if announced.Load() != 1 {
				t.Fatal("missing or duplicate owner announcement")
			}
			expectUnlockRequest(t, ch, "locked", nil, true)
			expectUnlockRequest(t, ch, "lock", nil, false)
			expectLoginRequest(t, ch, "-supported", nil, false)
			check := ssh.Marshal(struct{ Account string }{unlockOwner})
			unlock := ssh.Marshal(struct{ Account, Password string }{unlockOwner, samplePassword})
			expectUnlockRequest(t, ch, "unlock-account", ssh.Marshal(struct{ Account string }{"Other"}), false)
			expectUnlockRequest(t, ch, "unlock-account", check, true)
			expectUnlockRequest(t, ch, "unlock", ssh.Marshal(struct{ Account, Password string }{"Other", samplePassword}), false)
			expectUnlockRequest(t, ch, "unlock", unlock, false)
			expectUnlockRequest(t, ch, "unlock-account", check, true)
			expectUnlockRequest(t, ch, "unlock", unlock, mode != "failed")
			expectUnlockRequest(t, ch, "unlock-account", check, true)
			expectUnlockRequest(t, ch, "unlock", unlock, false)
			switch mode {
			case "shared":
				other := openDesktopChannel(t, client)
				authenticateFixture(t, other, mode)
				expectUnlockRequest(t, other, "lock", nil, false)
				other.Close()
				deadline := time.Now().Add(time.Second)
				for len(conns.List()) != 1 {
					if time.Now().After(deadline) {
						t.Fatal("second desktop did not close")
					}
					time.Sleep(time.Millisecond)
				}
			case "relocked":
				expectUnlockRequest(t, ch, "locked", nil, true)
			}
			expectUnlockRequest(t, ch, "lock", nil, mode == "exclusive")
			expectUnlockRequest(t, ch, "lock", nil, false)
			var wantLocks int32
			if mode == "exclusive" {
				wantLocks = 1
			}
			if submissions.Load() != 1 || locks.Load() != wantLocks {
				t.Fatalf("submissions=%d locks=%d", submissions.Load(), locks.Load())
			}
		})
	}
}
