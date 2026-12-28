package sshgateway

import (
	"context"
	"crypto/rand"
	"log/slog"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

type Decision string

const (
	Control     Decision = "control"
	View        Decision = "view"
	Rejected    Decision = "SVNC-5001"
	Expired     Decision = "SVNC-5002"
	Unavailable Decision = "SVNC-5003"
	Busy        Decision = "SVNC-5004"
)

type accessKey struct{}

// Global requests have a single consumer. Channel handlers read view only
// after observing allowed and compete for the one desktop using claimed.
type access struct {
	allowed, claimed               atomic.Bool
	filesOnly, view, asked, issued bool
	cancel                         context.CancelFunc
}

func restricted(ctx context.Context) bool {
	a, _ := ctx.Value(accessKey{}).(*access)
	return a != nil && a.allowed.Load() && a.view
}

func allowFiles(ctx context.Context) bool {
	a, _ := ctx.Value(accessKey{}).(*access)
	return ctx.Err() == nil && (a == nil || (a.allowed.Load() && !a.view))
}

// One decision admits one desktop. Its dependent file sessions end with it.
func claimDesktop(ctx context.Context) (func(), bool) {
	a, _ := ctx.Value(accessKey{}).(*access)
	if a == nil {
		return func() {}, true
	}
	if !a.allowed.Load() || a.filesOnly || ctx.Err() != nil || !a.claimed.CompareAndSwap(false, true) {
		return nil, false
	}
	return a.cancel, true
}

func (s *Server) ask(ctx context.Context) Decision {
	if s.Connections.Confirm == nil {
		return Unavailable
	}
	if !s.prompting.CompareAndSwap(false, true) {
		return Busy
	}
	defer s.prompting.Store(false)
	peer := ctx.Value(peerKey{}).(desktopPeer)
	seconds := s.cfg.VNC.ConfirmationSeconds()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	defer cancel()
	result := s.Connections.Confirm(ctx, peer.User, peer.Address, s.cfg.VNC.Confirmation, seconds)
	if ctx.Err() != nil {
		return Expired
	}
	switch result {
	case Control, View, Rejected, Unavailable, Expired, Busy:
		return result
	}
	return Unavailable
}

func (s *Server) handleAccess(ctx context.Context, r *ssh.Request, log *slog.Logger) bool {
	a, _ := ctx.Value(accessKey{}).(*access)
	if a == nil || a.filesOnly || !r.WantReply || len(r.Payload) != 0 {
		return false
	}
	switch r.Type {
	case "svnc-confirm@jumpvnc":
		if a.asked {
			return false
		}
		a.asked = true
		decision := s.ask(ctx)
		if decision == Control && s.cfg.VNC.ViewOnly {
			decision = View
		}
		log.Info("svnc.confirmation", "result", decision)
		if decision == Control || decision == View {
			a.view = decision == View
			a.allowed.Store(true)
			// A client cannot park an approval and open its first desktop indefinitely later.
			timer := time.AfterFunc(30*time.Second, func() {
				if a.claimed.CompareAndSwap(false, true) {
					a.cancel()
				}
			})
			context.AfterFunc(ctx, func() { timer.Stop() })
		}
		r.Reply(true, []byte(decision))
		return true
	case "svnc-file-ticket@jumpvnc":
		// guacd uses an independent transport. Never associate it by source IP or username.
		if a.issued || s.files == nil || s.cfg.SSH.PasswordFile == "" || !allowFiles(ctx) {
			return false
		}
		a.issued = true
		ticket := rand.Text()
		s.tickets.Store(ticket, ctx)
		timer := time.AfterFunc(30*time.Second, func() { s.tickets.Delete(ticket) })
		context.AfterFunc(ctx, func() { timer.Stop(); s.tickets.Delete(ticket) })
		r.Reply(true, []byte(ticket))
		return true
	}
	return false
}
