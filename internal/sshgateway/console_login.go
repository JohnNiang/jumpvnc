package sshgateway

import (
	"bytes"
	"context"
	"encoding/binary"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"

	"github.com/jumpserver/jumpvnc/internal/vnc"
)

// Count every desktop transport (including forwarding) before relaying any
// bytes. A new peer permanently invalidates an earlier unlock's right to lock.
type desktopAccess struct {
	mu         sync.Mutex
	count      int
	generation uint64
	lastTry    time.Time
}

func (a *desktopAccess) enter() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.count++
	a.generation++
}

func (a *desktopAccess) leave() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.count--
}

func (a *desktopAccess) exclusiveGeneration() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.count != 1 {
		return 0
	}
	return a.generation
}

// Observe only the trusted backend's prefix: RFB 3.8, one mandatory VNCAuth
// type, its 16-byte challenge and the successful SecurityResult. Other RFB
// variants can still display a desktop but never authorize a Windows login.
type rfbAuthProof struct {
	prefix [34]byte
	n      int
	ok     atomic.Bool
}

func (p *rfbAuthProof) Write(data []byte) (int, error) {
	if p.n < len(p.prefix) {
		p.n += copy(p.prefix[p.n:], data)
		if p.n == len(p.prefix) {
			p.ok.Store(bytes.Equal(p.prefix[:14], []byte("RFB 003.008\n\x01\x02")) && binary.BigEndian.Uint32(p.prefix[30:]) == 0)
			clear(p.prefix[:])
		}
	}
	return len(data), nil
}

// All requests for one subsystem are serialized by its channel reader.
type desktopUnlock struct {
	control    vnc.ConsoleControl
	account    func() string
	send       func(string, bool, []byte) (bool, error)
	proof      rfbAuthProof
	confirmed  string
	prepared   string
	owner      string
	generation uint64
	attempts   int
}

// SSH channel success replies have no payload. Announce the local account
// on this same channel and require the viewer to acknowledge it first.
func (u *desktopUnlock) announce(ctx context.Context, access *desktopAccess) bool {
	generation := access.exclusiveGeneration()
	if generation == 0 || u.account == nil || u.send == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	send, confirmed := u.send, u.confirmed
	done := make(chan string, 1)
	go func() {
		var result string
		defer func() { done <- result }()
		if !u.control(ctx, vnc.UnlockSupported, "", nil) {
			return
		}
		name := u.account()
		if !validAccount(name) || (confirmed != "" && confirmed != name) ||
			access.exclusiveGeneration() != generation || ctx.Err() != nil {
			return
		}
		ok, err := send("windows-unlock-owner@jumpvnc", true, ssh.Marshal(struct{ Account string }{name}))
		if ok && err == nil && ctx.Err() == nil && u.account() == name {
			result = name
		}
	}()
	select {
	case name := <-done:
		if name == "" || ctx.Err() != nil || access.exclusiveGeneration() != generation {
			return false
		}
		u.confirmed = name
		return true
	case <-ctx.Done():
		// SendRequest has no cancellation. Leave at most one outstanding
		// request until the SSH channel closes, without stopping RFB.
		u.send, u.confirmed, u.prepared = nil, "", ""
		return false
	}
}

func (u *desktopUnlock) serve(ctx context.Context, access *desktopAccess, requests <-chan *ssh.Request) {
	for {
		select {
		case <-ctx.Done():
			return
		case req, open := <-requests:
			if !open {
				return
			}
			ok := u.handle(ctx, access, req)
			if req.WantReply && req.Reply(ok, nil) != nil {
				return
			}
		}
	}
}

func (u *desktopUnlock) handle(ctx context.Context, access *desktopAccess, req *ssh.Request) bool {
	defer clear(req.Payload)
	if !req.WantReply || !u.proof.ok.Load() || ctx.Err() != nil || u.control == nil {
		return false
	}
	if req.Type == "windows-unlock-supported@jumpvnc" {
		return len(req.Payload) == 0 && u.announce(ctx, access)
	}
	if u.confirmed == "" {
		return false
	}
	switch req.Type {
	case "windows-locked@jumpvnc":
		locked := len(req.Payload) == 0 && access.exclusiveGeneration() != 0 && u.control(ctx, vnc.ConsoleLocked, "", nil)
		if locked && u.owner != "" {
			// A later lock cycle is not owned by this unlock.
			u.generation, u.owner, u.prepared, u.attempts = 0, "", "", 0
		}
		return locked
	case "windows-unlock-account@jumpvnc":
		u.prepared = ""
		account, rest, valid := loginField(req.Payload)
		// The Windows control also verifies the live WTS token's SID at
		// preflight, submission and relock, even after a successful probe.
		if !valid || len(rest) != 0 || string(account) != u.confirmed || access.exclusiveGeneration() == 0 ||
			!u.control(ctx, vnc.UnlockAccount, u.confirmed, nil) {
			return false
		}
		u.prepared = u.confirmed
		return true
	case "windows-unlock@jumpvnc":
		expected := u.prepared
		u.prepared = ""
		account, rest, valid := loginField(req.Payload)
		if !valid || string(account) != expected || expected != u.confirmed || u.attempts >= 2 || u.generation != 0 {
			return false
		}
		password, rest, valid := loginField(rest)
		if !valid || len(rest) != 0 {
			return false
		}
		// Keep admission and the bounded console operation mutually exclusive.
		// This guard never blocks the RFB data path of an existing session.
		access.mu.Lock()
		defer access.mu.Unlock()
		if access.count != 1 || time.Since(access.lastTry) < 5*time.Second || ctx.Err() != nil {
			return false
		}
		u.attempts++
		access.lastTry = time.Now()
		if !u.control(ctx, vnc.Unlock, expected, password) || ctx.Err() != nil {
			return false
		}
		u.generation, u.owner = access.generation, expected
		return true
	case "windows-lock@jumpvnc":
		if len(req.Payload) != 0 || u.owner == "" {
			return false
		}
		owner := u.owner
		u.owner = ""
		access.mu.Lock()
		defer access.mu.Unlock()
		return access.count == 1 && access.generation == u.generation && ctx.Err() == nil &&
			u.control(ctx, vnc.Lock, owner, nil)
	}
	return false
}

func loginField(b []byte) ([]byte, []byte, bool) {
	if len(b) < 4 {
		return nil, nil, false
	}
	n := binary.BigEndian.Uint32(b)
	if n == 0 || n > 1024 || n > uint32(len(b)-4) {
		return nil, nil, false
	}
	value := b[4 : 4+n]
	return value, b[4+n:], utf8.Valid(value) && bytes.IndexByte(value, 0) < 0
}

func validAccount(account string) bool {
	return account != "" && len(account) <= 1024 && utf8.ValidString(account) &&
		strings.TrimSpace(account) == account && !strings.ContainsAny(account, `\/@`) &&
		strings.IndexFunc(account, unicode.IsControl) < 0
}
