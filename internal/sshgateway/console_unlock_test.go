package sshgateway

import (
	"bytes"
	"context"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/jumpserver/jumpvnc/internal/vnc"
)

func TestConsoleOwnerRequiresValidLocalName(t *testing.T) {
	var access desktopAccess
	access.enter()
	defer access.leave()
	u := desktopUnlock{
		control: func(context.Context, vnc.ConsoleOperation, string, []byte) bool { return true },
		send: func(string, bool, []byte) (bool, error) {
			t.Error("disclosed an invalid account")
			return true, nil
		},
	}
	for _, name := range []string{"", " ", "trailing ", "domain\\user", ".\\user", "user@domain", "\xff", "abc\nx", "abc\x00", string(bytes.Repeat([]byte{'a'}, 1025))} {
		u.account = func() string { return name }
		if u.announce(t.Context(), &access) || u.confirmed != "" {
			t.Fatal("accepted an invalid account")
		}
	}
}

func TestConsoleOwnerInterruptedProbe(t *testing.T) {
	for _, mode := range []string{"unresponsive", "overlap", "account-changed"} {
		t.Run(mode, func(t *testing.T) {
			var access desktopAccess
			access.enter()
			defer access.leave()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			release := make(chan struct{})
			defer close(release)
			account := "Operator"
			u := desktopUnlock{
				control: func(context.Context, vnc.ConsoleOperation, string, []byte) bool { return true },
				account: func() string { return account },
				send: func(string, bool, []byte) (bool, error) {
					switch mode {
					case "unresponsive":
						cancel()
						<-release
					case "overlap":
						access.enter()
						access.leave()
					case "account-changed":
						account = "Other"
					}
					return true, nil
				},
			}
			if u.announce(ctx, &access) || u.confirmed != "" {
				t.Fatal("accepted interrupted owner handshake")
			}
			if mode == "unresponsive" && u.send != nil {
				t.Fatal("allowed a second pending owner request")
			}
		})
	}
}

func TestConsoleUnlockRejectsInvalidOrRepeatedRequests(t *testing.T) {
	var attempts int
	u := desktopUnlock{control: func(ctx context.Context, op vnc.ConsoleOperation, account string, password []byte) bool {
		switch op {
		case vnc.UnlockAccount:
			return account == "test"
		case vnc.Unlock:
			attempts++
		}
		return false
	}}
	u.confirmed = "test"
	u.proof.ok.Store(true)
	var access desktopAccess
	access.enter()
	defer access.leave()
	prepare := func() {
		payload := ssh.Marshal(struct{ Account string }{"test"})
		if !u.handle(t.Context(), &access, &ssh.Request{Type: "windows-unlock-account@jumpvnc", WantReply: true, Payload: payload}) {
			t.Fatal("failed account preflight")
		}
	}
	submit := func(account, password string, wantReply bool, suffix ...byte) {
		payload := ssh.Marshal(struct{ Account, Password string }{account, password})
		payload = append(payload, suffix...)
		if u.handle(t.Context(), &access, &ssh.Request{Type: "windows-unlock@jumpvnc", WantReply: wantReply, Payload: payload}) {
			t.Fatal("accepted invalid unlock")
		}
		if !bytes.Equal(payload, make([]byte, len(payload))) {
			t.Fatal("retained a password in the request")
		}
	}
	prepare()
	submit("other", "example", true)
	for _, invalid := range []string{"", "bad\x00input", "\xff", string(bytes.Repeat([]byte{'a'}, 1025))} {
		prepare()
		submit("test", invalid, true)
	}
	prepare()
	submit("test", "example", true, 1)
	prepare()
	submit("test", "example", false)
	prepare()
	access.enter()
	submit("test", "example", true)
	if u.handle(t.Context(), &access, &ssh.Request{Type: "windows-unlock-account@jumpvnc", WantReply: true, Payload: ssh.Marshal(struct{ Account string }{"test"})}) {
		t.Fatal("shared console accepted account preflight")
	}
	access.leave()
	if attempts != 0 {
		t.Fatalf("unexpected console submission count: %d", attempts)
	}
	for _, want := range []int{1, 1, 2, 2} {
		if want == 2 {
			access.lastTry = time.Now().Add(-time.Minute)
		}
		prepare()
		submit("test", "example", true)
		if attempts != want {
			t.Fatalf("submission count %d, want %d", attempts, want)
		}
	}
}
