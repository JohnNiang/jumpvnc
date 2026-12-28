package sshgateway

import (
	"context"
	"io"
	"log/slog"
	"net"
	"strconv"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/jumpserver/jumpvnc/internal/vnc"
)

type forwardRequest struct {
	Host       string
	Port       uint32
	OriginHost string
	OriginPort uint32
}

func (s *Server) forward(ctx context.Context, incoming ssh.NewChannel, log *slog.Logger) {
	var req forwardRequest
	if err := ssh.Unmarshal(incoming.ExtraData(), &req); err != nil || len(req.Host) > 253 || req.Port == 0 || req.Port > 65535 {
		incoming.Reject(ssh.Prohibited, "invalid forwarding request")
		log.Info("ssh.forward", "result", "denied", "reason", "invalid_payload")
		return
	}
	target := net.JoinHostPort(req.Host, strconv.FormatUint(uint64(req.Port), 10))
	log = log.With("target", target)
	if !s.cfg.SSH.AllowVNC || target != s.cfg.VNC.Listen {
		incoming.Reject(ssh.Prohibited, "forwarding target not permitted")
		log.Info("ssh.forward", "result", "denied", "reason", "target_policy")
		return
	}

	finish, ok := claimDesktop(ctx)
	if !ok {
		incoming.Reject(ssh.Prohibited, "confirmation required")
		return
	}
	defer finish()
	backend, err := s.dialVNC(ctx)
	if err != nil {
		incoming.Reject(ssh.ConnectionFailed, "VNC backend unavailable")
		log.Info("ssh.forward", "result", "failed", "reason", "backend_unavailable")
		return
	}
	defer backend.Close()
	ctx, cancel := backend.Context(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { backend.Close() })
	defer stop()

	channel, requests, err := incoming.Accept()
	if err != nil {
		log.Info("ssh.forward", "result", "failed", "reason", "channel_closed")
		return
	}
	defer channel.Close()
	done := make(chan struct{})
	defer close(done)
	go denyRequests(requests, done, log)

	log.Info("ssh.forward", "result", "allowed")
	s.relayVNC(ctx, channel, backend, nil, log)
}

// desktopStream supports half-close for both SSH channels and TCP viewers.
type desktopStream interface {
	io.ReadWriteCloser
	CloseWrite() error
}

func (s *Server) relayVNC(ctx context.Context, channel desktopStream, backend vnc.Desktop, requests <-chan *ssh.Request, log *slog.Logger) {
	s.desktops.enter()
	defer s.desktops.leave()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	viewOnly := s.cfg.VNC.ViewOnly || restricted(ctx)
	var unlock desktopUnlock
	download := io.TeeReader(backend.TCPConn, &unlock.proof)
	if s.Connections != nil {
		peer, _ := ctx.Value(peerKey{}).(desktopPeer)
		untrack := s.Connections.track(peer, viewOnly, &unlock.proof, cancel)
		defer untrack()
	}
	if requests != nil {
		ch, ok := channel.(ssh.Channel)
		if ok && backend.Control != nil && backend.ConsoleAccount != nil &&
			!viewOnly && !s.cfg.VNC.Compatibility.Enabled && s.cfg.VNC.Engine == "libvncserver" {
			unlock.control = backend.Control
			unlock.account = backend.ConsoleAccount
			unlock.send = ch.SendRequest
			go unlock.serve(ctx, &s.desktops, requests)
		} else {
			go denyRequests(requests, ctx.Done(), log)
		}
	}
	stop := context.AfterFunc(ctx, func() { backend.Close(); channel.Close() })
	defer stop()
	start := time.Now()
	log.Info("vnc.session", "event", "start")
	type transfer struct {
		bytes int64
		err   error
	}
	toVNC := make(chan transfer, 1)
	go func() {
		n, err := io.Copy(backend.TCPConn, channel)
		backend.CloseWrite()
		if !closedNormally(err) {
			backend.Close()
			channel.Close()
		}
		toVNC <- transfer{n, err}
	}()
	downloaded, copyErr := io.Copy(channel, download)
	channel.CloseWrite()
	if !closedNormally(copyErr) {
		backend.Close()
		channel.Close()
	}
	upload := <-toVNC
	reason := "eof"
	switch {
	case ctx.Err() != nil:
		reason = "shutdown"
	case !closedNormally(copyErr) || !closedNormally(upload.err):
		reason = "io_error"
	}
	log.Info("vnc.session", "event", "end", "reason", reason, "duration_ms", time.Since(start).Milliseconds(),
		"bytes_to_vnc", upload.bytes, "bytes_from_vnc", downloaded)
}
