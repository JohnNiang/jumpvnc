package main

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"golang.org/x/crypto/ssh"
)

// UnlockState is the only information about a saved Windows login sent to a page.
type UnlockState struct {
	Supported bool   `json:"supported"`
	Retryable bool   `json:"retryable,omitempty"`
	Locked    bool   `json:"locked"`
	Saved     bool   `json:"saved"`
	Account   string `json:"account"`
	Auto      bool   `json:"auto"`
	Lock      bool   `json:"lock"`
	Problem   string `json:"problem"`
}

type desktopUnlock struct {
	target       Profile
	fingerprint  string
	mu           sync.Mutex
	probeMu      sync.Mutex
	probe        *consoleAccount
	disabled     bool
	settings     unlockSettings
	autoConsumed atomic.Bool
	closing      atomic.Bool
	submitting   atomic.Bool
	relock       atomic.Bool
	owned        bool
}

type consoleAccount struct{ Account string }

// A channel success reply has no payload. The agent announces its local
// console owner in the opposite direction during capability negotiation.
// Never accept an unsolicited name or let a second announcement retarget
// the local password prompt.
func (s *session) desktopRequests(requests <-chan *ssh.Request) {
	for req := range requests {
		if !req.WantReply {
			if req.Type == "svnc-confirm@jumpvnc" && len(req.Payload) <= 7 {
				s.confirmationStatus(string(req.Payload))
				continue
			}
			if req.Type == "svnc-error@jumpvnc" && len(req.Payload) == 9 && s.failure == "" {
				switch code := string(req.Payload); code {
				case "SVNC-0000", "SVNC-1001", "SVNC-1002", "SVNC-1003", "SVNC-1004",
					"SVNC-2001", "SVNC-2002", "SVNC-2003", "SVNC-3001", "SVNC-3002", "SVNC-3003", "SVNC-5001", "SVNC-5002", "SVNC-5003", "SVNC-5004":
					s.failure = code
				}
			}
			continue
		}
		ok := s.unlock != nil && req.Type == "windows-unlock-owner@jumpvnc" && s.unlock.acceptOwner(req.Payload)
		if req.Reply(ok, nil) != nil {
			return
		}
	}
}

func (u *desktopUnlock) acceptOwner(data []byte) bool {
	u.probeMu.Lock()
	defer u.probeMu.Unlock()
	if u.probe == nil || u.probe.Account != "" || len(data) > 1028 {
		return false
	}
	var owner consoleAccount
	if ssh.Unmarshal(data, &owner) != nil || !validConsoleAccount(owner.Account) {
		return false
	}
	*u.probe = owner
	return true
}

func (s *session) consoleOwner() string {
	u := s.unlock
	u.probeMu.Lock()
	u.probe = &consoleAccount{}
	u.probeMu.Unlock()
	ok := s.consoleRequest("windows-unlock-supported", nil)
	u.probeMu.Lock()
	account := u.probe.Account
	u.probe = nil
	u.probeMu.Unlock()
	if !ok {
		return ""
	}
	return account
}

func (v *Viewer) unlockSession(ctx context.Context, id string) (*viewerSession, *session) {
	page, err := v.caller(ctx)
	if err != nil || page.launch != nil || page.server.FromJumpServer || page.server.FromJumpServerFile ||
		page.store == nil || !page.store.unlockAvailable() {
		return nil, nil
	}
	s, err := page.desktop.sessionByID(id)
	if err != nil || s.unlock == nil || s.unlock.fingerprint == "" {
		return nil, nil
	}
	return page, s
}

func (s *session) consoleRequest(name string, payload []byte) bool {
	ok, _ := s.consoleReply(name, payload)
	return ok
}

func (s *session) consoleReply(name string, payload []byte) (accepted, timedOut bool) {
	if s.ctx.Err() != nil || (s.unlock.disabled && name != "windows-lock") {
		return false, false
	}
	send := func() (bool, bool) {
		start := time.Now()
		ok, err := s.pingChannel.SendRequest(name+"@jumpvnc", true, payload)
		if err != nil || s.ctx.Err() != nil {
			return false, false
		}
		// SSH replies have no reason code. Only an explicit rejection after
		// the agent's full unlock deadline is a possible timeout.
		return ok, !ok && name == "windows-unlock" && time.Since(start) >= 8*time.Second
	}
	// A slow optional probe must not tear down the RFB session. If a peer
	// stops answering, leave at most one pending request until SSH closes.
	if name != "windows-unlock" && name != "windows-lock" {
		done := make(chan bool, 1)
		go func() {
			ok, _ := send()
			done <- ok
		}()
		select {
		case ok := <-done:
			return ok, false
		case <-s.ctx.Done():
			return false, false
		case <-time.After(3 * time.Second):
			s.unlock.disabled = true
			return false, false
		}
	}
	// A pending operation must finish before we clear its payload. The SSH
	// channel has no per-request deadline, so abort on an unresponsive peer.
	timeout := 3 * time.Second
	if name == "windows-unlock" {
		timeout = 11 * time.Second
	}
	timer := time.AfterFunc(timeout, func() { s.closeWithError(context.DeadlineExceeded) })
	defer timer.Stop()
	return send()
}

func (u *desktopUnlock) state(locked bool, problem string) UnlockState {
	if u.disabled {
		return UnlockState{}
	}
	return UnlockState{Supported: true, Locked: locked, Saved: u.settings.Revision != "", Account: u.settings.Account,
		Auto: u.settings.Auto, Lock: u.settings.Lock, Problem: problem}
}

func (v *Viewer) UnlockStatus(ctx context.Context, id string) UnlockState {
	page, s := v.unlockSession(ctx, id)
	if s == nil {
		return UnlockState{}
	}
	u := s.unlock
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.settings.Account == "" {
		account := s.consoleOwner()
		if account == "" {
			// A second viewer can temporarily prevent exclusive console
			// discovery. Only retry status, never a login or a hung request.
			u.autoConsumed.Store(true)
			return UnlockState{Retryable: !u.disabled && !u.closing.Load() && s.ctx.Err() == nil}
		}
		settings, err := page.store.unlockSettings(page.server.ID, u.target, u.fingerprint)
		if err != nil {
			u.autoConsumed.Store(true)
			return UnlockState{Retryable: true}
		}
		if settings.Account != account {
			settings = unlockSettings{Account: account}
		}
		u.settings = settings
	}
	locked := s.consoleRequest("windows-locked", nil)
	if !locked || !u.settings.Auto {
		u.autoConsumed.Store(true)
	}
	if locked {
		// The console was locked again. A later manual login isn't ours.
		u.owned = false
		u.relock.Store(false)
	}
	return u.state(locked, "")
}

func validConsoleAccount(account string) bool {
	return account != "" && len(account) <= 1024 && utf8.ValidString(account) &&
		strings.TrimSpace(account) == account && !strings.ContainsAny(account, `\/@`) &&
		strings.IndexFunc(account, unicode.IsControl) < 0
}

func validUnlockPassword(password string) bool {
	return len(password) <= 1024 && !strings.ContainsRune(password, 0) && utf8.ValidString(password)
}

func (v *Viewer) SaveUnlock(ctx context.Context, id, password string, auto, lock, forget bool) UnlockState {
	page, s := v.unlockSession(ctx, id)
	if s == nil {
		return UnlockState{}
	}
	u := s.unlock
	u.mu.Lock()
	defer u.mu.Unlock()
	account := u.settings.Account
	if account == "" || u.closing.Load() {
		return UnlockState{}
	}
	locked := s.consoleRequest("windows-locked", nil)
	if !validUnlockPassword(password) ||
		(forget && password != "") || (!forget && auto && password == "" && u.settings.Revision == "") {
		return u.state(locked, "invalid")
	}
	if forget && u.settings.Revision == "" {
		return u.state(locked, "invalid")
	}
	if forget {
		account, auto, lock = "", false, false
	} else if password != "" && !s.consoleRequest("windows-unlock-account", ssh.Marshal(consoleAccount{account})) {
		return u.state(locked, "account")
	}
	settings, err := page.store.saveUnlock(page.server.ID, u.target, u.fingerprint, account, password, auto, lock)
	if err != nil {
		return u.state(locked, "storage")
	}
	if forget {
		settings.Account = u.settings.Account
	}
	u.settings = settings
	u.autoConsumed.Store(true)
	u.relock.Store(u.owned && settings.Lock)
	return u.state(locked, "")
}

func (v *Viewer) unlockForeground(ctx context.Context, page *viewerSession) bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return ctx.Err() == nil && mygo.CallerPage(ctx) == v.front && v.sessions[v.front] == page
}

func (v *Viewer) UnlockWindows(ctx context.Context, id string, automatic bool) UnlockState {
	return v.unlockWindows(ctx, id, automatic, nil)
}

// UnlockAndSave is only for explicit confirmation of a first password.
func (v *Viewer) UnlockAndSave(ctx context.Context, id, password string) UnlockState {
	return v.unlockWindows(ctx, id, false, &password)
}

func (v *Viewer) unlockWindows(ctx context.Context, id string, automatic bool, firstPassword *string) UnlockState {
	page, s := v.unlockSession(ctx, id)
	if s == nil {
		return UnlockState{}
	}
	u := s.unlock
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.settings.Account == "" || u.closing.Load() || (firstPassword == nil && u.settings.Revision == "") {
		return UnlockState{}
	}
	consumed := u.autoConsumed.Swap(true)
	locked := s.consoleRequest("windows-locked", nil)
	if firstPassword != nil && (u.settings.Revision != "" || *firstPassword == "" || !validUnlockPassword(*firstPassword)) {
		return u.state(locked, "invalid")
	}
	if !locked || (automatic && (consumed || !u.settings.Auto || time.Since(s.started) > 20*time.Second)) {
		return u.state(locked, "")
	}
	if !v.unlockForeground(ctx, page) {
		return u.state(true, "manual")
	}
	account := u.settings.Account
	if !s.consoleRequest("windows-unlock-account", ssh.Marshal(consoleAccount{account})) {
		return u.state(true, "account")
	}
	var password []byte
	if firstPassword != nil {
		password = []byte(*firstPassword)
	} else {
		var err error
		password, err = page.store.unlockPassword(page.server.ID, u.target, u.fingerprint, u.settings)
		if err != nil || len(password) == 0 {
			return u.state(true, "storage")
		}
	}
	defer clear(password)
	// A keychain prompt can outlive a tab or a foreground session.
	if _, live := v.unlockSession(ctx, id); live != s || ctx.Err() != nil || !s.consoleRequest("windows-locked", nil) {
		return u.state(false, "unavailable")
	}
	// An explicit close must either cancel this attempt or wait until we
	// know whether it owns the console. Don't wait on a keychain prompt.
	u.submitting.Store(u.settings.Lock)
	defer u.submitting.Store(false)
	if u.closing.Load() || !v.unlockForeground(ctx, page) || (automatic && time.Since(s.started) > 20*time.Second) {
		return u.state(true, "manual")
	}
	payload := ssh.Marshal(struct {
		Account  string
		Password []byte
	}{account, password})
	ok, timedOut := s.consoleReply("windows-unlock", payload)
	clear(payload)
	current := func() bool {
		_, live := v.unlockSession(ctx, id)
		return live == s && !u.closing.Load() && v.unlockForeground(ctx, page)
	}
	if !ok {
		locked = s.consoleRequest("windows-locked", nil)
		if timedOut && locked && current() {
			return u.state(true, "timeout")
		}
		return u.state(locked, "manual")
	}
	u.owned = true
	u.relock.Store(u.settings.Lock)
	if firstPassword != nil {
		if !current() {
			return u.state(false, "saveFailed")
		}
		settings, err := page.store.saveUnlock(page.server.ID, u.target, u.fingerprint, account, *firstPassword, false, u.settings.Lock)
		if err != nil {
			return u.state(false, "saveFailed")
		}
		u.settings = settings
	}
	return u.state(false, "")
}

func (v *Viewer) LockBeforeDisconnect(ctx context.Context, id string) bool {
	if _, s := v.unlockSession(ctx, id); s != nil {
		return s.lockBeforeClose()
	}
	return true
}

// Return false only when a requested lock could not be confirmed.
func (s *session) lockBeforeClose() bool {
	u := s.unlock
	if u == nil {
		return true
	}
	u.closing.Store(true)
	if u.submitting.Load() || u.relock.Load() {
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.relock.Load() {
			confirmed := s.consoleRequest("windows-lock", nil)
			u.relock.Store(false)
			u.owned = false
			return confirmed
		}
	}
	return true
}

// Destroying a WebView can close its local websocket just before the native
// close handler runs. Only that handler may request a lock, never EOF itself.
func (s *session) waitForExplicitLock() {
	if s.unlock == nil {
		return
	}
	timeout := 3500 * time.Millisecond
	if s.unlock.submitting.Load() {
		timeout += 11 * time.Second
	} else if !s.unlock.relock.Load() {
		return
	}
	select {
	case <-s.ctx.Done():
	case <-time.After(timeout):
	}
}
