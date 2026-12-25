package main

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo"
	"golang.org/x/crypto/ssh"
)

type unlockChannel struct {
	ssh.Channel
	owner                  string
	unlock                 *desktopUnlock
	locked, refuse, shared bool
	unlockErr              error
	calls, submits, locks  int
	onRequest              func(string)
}

func (c *unlockChannel) SendRequest(name string, wantReply bool, data []byte) (bool, error) {
	if c.onRequest != nil {
		c.onRequest(name)
	}
	c.calls++
	if !wantReply {
		return false, nil
	}
	switch name {
	case "windows-unlock-supported@jumpvnc":
		if c.shared {
			return false, nil
		}
		return c.unlock.acceptOwner(ssh.Marshal(consoleAccount{c.owner})), nil
	case "windows-locked@jumpvnc":
		return c.locked, nil
	case "windows-unlock-account@jumpvnc":
		var req struct{ Account string }
		return ssh.Unmarshal(data, &req) == nil && req.Account == c.owner, nil
	case "windows-unlock@jumpvnc":
		c.submits++
		if c.unlockErr != nil {
			return false, c.unlockErr
		}
		var req struct{ Account, Password string }
		if c.refuse || !c.locked || ssh.Unmarshal(data, &req) != nil || req.Account != "test-user" || req.Password != " unlock-only " {
			return false, nil
		}
		c.locked = false
		return true, nil
	case "windows-lock@jumpvnc":
		c.locks++
		c.locked = true
		return true, nil
	}
	return false, nil
}

func unlockViewer(t *testing.T, auto, lock bool) (*Viewer, *session, *unlockChannel) {
	t.Helper()
	store, server, settings := savedUnlockFixture(t)
	if _, err := store.saveUnlock(server.ID, server.Profile, testUnlockKey, settings.Account, "", auto, lock); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	remote := &unlockChannel{locked: true, owner: "test-user"}
	s := &session{id: "session", ctx: ctx, cancel: cancel, started: time.Now(), pingChannel: remote,
		unlock: &desktopUnlock{target: server.Profile, fingerprint: testUnlockKey}}
	remote.unlock = s.unlock
	page := &viewerSession{desktop: &Desktop{current: s}, server: server, store: store}
	t.Cleanup(page.desktop.Disconnect)
	return &Viewer{sessions: map[*mygo.Page]*viewerSession{nil: page}}, s, remote
}

func TestViewerUnlockExplicitClose(t *testing.T) {
	for _, mode := range []string{"detach", "disconnect", "network loss", "another lock", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			v, s, remote := unlockViewer(t, true, mode != "disabled")
			ctx := t.Context()
			if state := v.UnlockStatus(ctx, s.id); !state.Supported || !state.Auto || !state.Locked || !state.Saved {
				t.Fatalf("initial state: %+v", state)
			}
			if state := v.UnlockWindows(ctx, s.id, true); state.Locked || state.Problem != "" || remote.submits != 1 {
				t.Fatalf("unlock: %+v", state)
			}
			want := 0
			switch mode {
			case "detach":
				v.detach(nil)
				v.closing.Wait()
				want = 1
			case "disconnect":
				v.LockBeforeDisconnect(ctx, s.id)
				v.LockBeforeDisconnect(ctx, s.id)
				want = 1
			case "another lock":
				remote.locked = true
				v.UnlockStatus(ctx, s.id)
				remote.locked = false
				v.LockBeforeDisconnect(ctx, s.id)
			case "disabled":
				v.LockBeforeDisconnect(ctx, s.id)
			}
			if mode != "detach" {
				if _, err := v.Disconnect(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if remote.locks != want {
				t.Fatalf("lock requests %d want %d", remote.locks, want)
			}
		})
	}
}

func TestViewerUnlockGuards(t *testing.T) {
	for _, mode := range []string{"grant", "JumpServer", "ticket", "stale", "other host", "background", "already unlocked", "reconnect", "late", "failed"} {
		t.Run(mode, func(t *testing.T) {
			v, s, remote := unlockViewer(t, true, true)
			page := v.sessions[nil]
			id := s.id
			want := 0
			switch mode {
			case "grant":
				page.launch = &jumpServerLaunch{}
			case "JumpServer":
				page.server.FromJumpServer = true
			case "ticket":
				page.server.FromJumpServerFile = true
			case "stale":
				id = "previous"
			case "other host":
				s.unlock.fingerprint = "SHA256:another"
			case "background":
				v.front = &mygo.Page{}
			case "already unlocked":
				remote.locked = false
			case "reconnect":
				s.unlock.autoConsumed.Store(true)
			case "late":
				s.started = s.started.Add(-time.Minute)
			case "failed":
				remote.refuse = true
				want = 1
			}
			ctx := t.Context()
			v.UnlockStatus(ctx, id)
			remote.locked = true
			v.UnlockWindows(ctx, id, true)
			v.UnlockWindows(ctx, id, true)
			v.LockBeforeDisconnect(ctx, id)
			if remote.submits != want || remote.locks != 0 {
				t.Fatalf("unexpected submits %d locks %d", remote.submits, remote.locks)
			}
			if (mode == "grant" || mode == "JumpServer" || mode == "ticket" || mode == "stale") && remote.calls != 0 {
				t.Fatal("probed an ineligible session")
			}
		})
	}
}

func TestViewerUnlockSettings(t *testing.T) {
	v, s, remote := unlockViewer(t, false, false)
	ctx := t.Context()
	before := v.UnlockStatus(ctx, s.id)
	if before.Auto || before.Lock {
		t.Fatal("unexpected initial switches")
	}
	if got := v.SaveUnlock(ctx, s.id, "sample\x00", true, true, false); got.Problem != "invalid" {
		t.Fatalf("invalid password: %+v", got)
	}
	remote.owner = "other"
	if got := v.SaveUnlock(ctx, s.id, "sample", true, true, false); got.Problem != "account" {
		t.Fatalf("mismatched owner: %+v", got)
	}
	remote.owner = "test-user"
	if got := v.SaveUnlock(ctx, s.id, "", true, true, false); !got.Auto || !got.Lock || got.Problem != "" {
		t.Fatalf("switches: %+v", got)
	}
	v.UnlockWindows(ctx, s.id, true)
	if remote.submits != 0 {
		t.Fatal("enabling automatic unlock triggered a submission")
	}
	if got := v.UnlockWindows(ctx, s.id, false); got.Locked || remote.submits != 1 {
		t.Fatalf("manual unlock: %+v", got)
	}
	if got := v.SaveUnlock(ctx, s.id, "", false, false, true); got.Saved || got.Auto || got.Lock || got.Problem != "" || got.Account != "test-user" {
		t.Fatalf("forget: %+v", got)
	}
	v.LockBeforeDisconnect(ctx, s.id)
	if remote.locks != 0 {
		t.Fatal("locked after forget")
	}
}

func TestUnlockStatusRecoversAfterExclusiveAccessReturns(t *testing.T) {
	v, s, remote := unlockViewer(t, true, false)
	ctx := t.Context()
	remote.shared = true
	if got := v.UnlockStatus(ctx, s.id); got != (UnlockState{Retryable: true}) {
		t.Fatalf("unexpected shared desktop status: %+v", got)
	}
	remote.shared = false
	if got := v.UnlockStatus(ctx, s.id); !got.Supported || !got.Locked || !got.Auto || got.Retryable {
		t.Fatalf("did not recover verified status: %+v", got)
	}
	v.UnlockWindows(ctx, s.id, true)
	if remote.submits != 0 {
		t.Fatal("a delayed status check allowed automatic login")
	}
}

func TestUnlockDetectedAccount(t *testing.T) {
	v, s, remote := unlockViewer(t, true, true)
	ctx := t.Context()
	if s.unlock.acceptOwner(ssh.Marshal(consoleAccount{"forged"})) {
		t.Fatal("unsolicited owner accepted")
	}
	for _, name := range []string{"", " user", "domain\\local", "a@b", "test\x00name", "other\n"} {
		remote.owner = name
		if state := v.UnlockStatus(ctx, s.id); state.Supported {
			t.Fatal("invalid Windows owner accepted")
		}
	}
	remote.owner = "new-user"
	state := v.UnlockStatus(ctx, s.id)
	if !state.Supported || state.Account != "new-user" || state.Saved || state.Auto || state.Lock {
		t.Fatalf("new console owner inherited prior settings: %+v", state)
	}
	v.UnlockWindows(ctx, s.id, true)
	if remote.submits != 0 || s.unlock.acceptOwner(ssh.Marshal(consoleAccount{"test-user"})) {
		t.Fatal("stale account used")
	}
}

func TestUnlockFirstPassword(t *testing.T) {
	v, s, remote := unlockViewer(t, false, false)
	ctx := t.Context()
	v.UnlockStatus(ctx, s.id)
	v.SaveUnlock(ctx, s.id, "", false, false, true)
	if result := v.SaveUnlock(ctx, s.id, "", true, false, false); result.Problem != "invalid" {
		t.Fatal("auto unlock accepted without a password")
	}
	state := v.SaveUnlock(ctx, s.id, "", false, true, false)
	if !state.Lock || state.Saved || state.Problem != "" {
		t.Fatalf("independent lock switch: %+v", state)
	}
	s.unlock.settings = unlockSettings{}
	if state = v.UnlockStatus(ctx, s.id); !state.Lock || state.Saved || state.Account != "test-user" {
		t.Fatalf("restore before first password: %+v", state)
	}
	state = v.SaveUnlock(ctx, s.id, " unlock-only ", true, true, false)
	if state.Problem != "" || !state.Saved || !state.Lock || !state.Auto || state.Account != remote.owner {
		t.Fatalf("password-only prompt: %+v", state)
	}
	v.UnlockWindows(ctx, s.id, true)
	if remote.submits != 0 {
		t.Fatal("turning on auto unlock submitted a password immediately")
	}
	if state = v.UnlockWindows(ctx, s.id, false); state.Locked || remote.submits != 1 {
		t.Fatalf("manual unlock: %+v", state)
	}
}

func firstUnlockViewer(t *testing.T, lock bool) (*Viewer, *session, *unlockChannel) {
	t.Helper()
	v, s, remote := unlockViewer(t, false, false)
	ctx := t.Context()
	v.UnlockStatus(ctx, s.id)
	v.SaveUnlock(ctx, s.id, "", false, false, true)
	if got := v.SaveUnlock(ctx, s.id, "", false, lock, false); !got.Supported || got.Saved || got.Lock != lock || got.Problem != "" {
		t.Fatalf("first unlock settings: %+v", got)
	}
	return v, s, remote
}

func TestUnlockAndSaveCommit(t *testing.T) {
	for _, mode := range []string{"save", "lock", "storage failure", "background during unlock", "close during unlock"} {
		t.Run(mode, func(t *testing.T) {
			lock := mode != "save"
			v, s, remote := firstUnlockViewer(t, lock)
			ctx := t.Context()
			page := v.sessions[nil]
			mem := page.store.unlocks.(*memoryPasswordStore)
			mem.failSet = mode == "storage failure"
			mem.beforeSet = func() {
				if remote.locked || remote.submits != 1 {
					t.Fatal("stored the first password before a confirmed unlock")
				}
			}
			remote.onRequest = func(name string) {
				if name != "windows-unlock@jumpvnc" {
					return
				}
				switch mode {
				case "background during unlock":
					v.front = &mygo.Page{}
				case "close during unlock":
					v.detach(nil)
				}
			}
			result := v.UnlockAndSave(ctx, s.id, " unlock-only ")
			saved := mode == "save" || mode == "lock"
			if !result.Supported || result.Locked || result.Auto || result.Saved != saved || result.Lock != lock || remote.submits != 1 {
				t.Fatalf("unexpected unlock result: %+v", result)
			}
			if saved && result.Problem != "" || !saved && result.Problem != "saveFailed" {
				t.Fatalf("unexpected save result: %+v", result)
			}
			stored, err := page.store.unlockSettings(page.server.ID, s.unlock.target, s.unlock.fingerprint)
			if err != nil || (stored.Revision != "") != saved || stored.Lock != lock || stored.Auto {
				t.Fatalf("incorrect settings after unlock: %v", err)
			}
			if saved {
				remote.locked = true
				v.UnlockAndSave(ctx, s.id, "replacement")
				if remote.submits != 1 {
					t.Fatal("submitted another first password over a saved credential")
				}
				remote.locked = false
			}
			v.LockBeforeDisconnect(ctx, s.id)
			v.closing.Wait()
			if (remote.locks == 1) != lock {
				t.Fatalf("wrong ownership after unlock, lock requests: %d", remote.locks)
			}
		})
	}
}

func TestUnlockAndSaveGuards(t *testing.T) {
	for _, mode := range []string{"empty", "invalid", "grant", "wrong owner", "stale", "unlocked", "background", "changed before submit", "rejected", "expired"} {
		t.Run(mode, func(t *testing.T) {
			v, s, remote := firstUnlockViewer(t, true)
			page := v.sessions[nil]
			id, password := s.id, " unlock-only "
			switch mode {
			case "empty":
				password = ""
			case "invalid":
				password = "x\x00"
			case "grant":
				page.launch = &jumpServerLaunch{}
			case "wrong owner":
				remote.owner = "other"
			case "stale":
				id = "expired"
			case "unlocked":
				remote.locked = false
			case "background":
				v.front = &mygo.Page{}
			case "changed before submit":
				remote.onRequest = func(name string) {
					if name == "windows-unlock-account@jumpvnc" {
						remote.locked = false
					}
				}
			case "rejected":
				remote.refuse = true
			case "expired":
				s.cancel()
			}
			got := v.UnlockAndSave(t.Context(), id, password)
			if got.Saved || s.unlock.owned || len(page.store.unlocks.(*memoryPasswordStore).values) != 1 {
				t.Fatal("saved an unconfirmed password or acquired ownership")
			}
			if mode == "rejected" {
				if remote.submits != 1 || !got.Locked || got.Problem != "manual" {
					t.Fatalf("wrong rejection result: %+v", got)
				}
			} else if remote.submits != 0 {
				t.Fatal("submitted despite invalid context")
			}
		})
	}
}

func TestUnlockTimeout(t *testing.T) {
	for _, mode := range []string{"first", "saved", "slow recheck", "transport error", "unlocked", "background", "expired"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				v, s, remote := firstUnlockViewer(t, false)
				ctx := t.Context()
				if mode == "saved" {
					v.SaveUnlock(ctx, s.id, " unlock-only ", true, false, false)
				}
				remote.refuse = true
				remote.onRequest = func(name string) {
					if name == "windows-locked@jumpvnc" && remote.submits > 0 && mode == "slow recheck" {
						time.Sleep(2 * time.Second)
					}
					if name != "windows-unlock@jumpvnc" {
						return
					}
					if mode == "slow recheck" {
						time.Sleep(7 * time.Second)
						return
					}
					time.Sleep(8 * time.Second)
					switch mode {
					case "transport error":
						remote.unlockErr = context.DeadlineExceeded
					case "unlocked":
						remote.locked = false
					case "background":
						v.front = &mygo.Page{}
					case "expired":
						s.cancel()
					}
				}
				var result UnlockState
				if mode == "saved" {
					result = v.UnlockWindows(ctx, s.id, false)
				} else {
					result = v.UnlockAndSave(ctx, s.id, " unlock-only ")
				}
				want := "manual"
				if mode == "first" || mode == "saved" {
					want = "timeout"
				}
				if result.Problem != want || result.Saved != (mode == "saved") || result.Locked != (mode != "unlocked" && mode != "expired") || remote.submits != 1 {
					t.Fatalf("unlock result: %+v, attempts: %d", result, remote.submits)
				}
			})
		})
	}
}

func TestUnlockProbeTimeoutKeepsDesktop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v, s, remote := unlockViewer(t, false, false)
		release := make(chan struct{})
		defer close(release)
		remote.onRequest = func(string) { <-release }
		if got := v.UnlockStatus(t.Context(), s.id); got.Supported || got.Retryable || s.ctx.Err() != nil || !s.unlock.disabled {
			t.Fatal("optional request timeout affected the session")
		}
	})
}

func TestCloseDuringUnlock(t *testing.T) {
	v, s, remote := unlockViewer(t, true, true)
	ctx := t.Context()
	v.UnlockStatus(ctx, s.id)
	remote.onRequest = func(name string) {
		if name == "windows-unlock@jumpvnc" {
			v.detach(nil)
		}
	}
	v.UnlockWindows(ctx, s.id, true)
	v.closing.Wait()
	if remote.submits != 1 || remote.locks != 1 {
		t.Fatal("close missed the in-flight unlock")
	}
}
