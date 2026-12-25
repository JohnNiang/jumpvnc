package main

import (
	"context"
	"io"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type slowFileOpen struct {
	ssh.Conn
	release chan struct{}
	channel *lateFileChannel
	calls   atomic.Int32
}

func (c *slowFileOpen) OpenChannel(string, []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	c.calls.Add(1)
	<-c.release
	return c.channel, nil, nil
}

type lateFileChannel struct {
	ssh.Channel
	closed atomic.Bool
}

func (c *lateFileChannel) Close() error {
	c.closed.Store(true)
	return nil
}

func TestLateFileChannelIsDiscarded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := &slowFileOpen{release: make(chan struct{}), channel: new(lateFileChannel)}
		s := &session{ctx: t.Context(), ssh: &ssh.Client{Conn: peer}}
		for range 2 {
			if got := s.openFiles(t.Context()); got.State != "timeout" {
				t.Fatalf("unexpected result: %+v", got)
			}
		}
		close(peer.release)
		synctest.Wait()
		if peer.calls.Load() != 1 || !peer.channel.closed.Load() || s.files != nil {
			t.Fatal("late channel was retained or another open was queued")
		}
	})
}

func TestFileServiceAfterDesktop(t *testing.T) {
	for _, first := range []string{"failed", "timeout", "denied", "location"} {
		t.Run(first, func(t *testing.T) {
			testDesktopSession(t, "subsystem", &fileServiceFixture{first: first, closed: make(chan struct{})})
		})
	}
}

type fileServiceFixture struct {
	first    string
	attempts atomic.Int32
	closed   chan struct{}
}

func (f *fileServiceFixture) serve(stream ssh.Channel, request *ssh.Request) {
	if f.attempts.Add(1) == 1 && f.first != "location" {
		defer close(f.closed)
		request.Reply(f.first != "denied", nil)
		if f.first == "timeout" {
			// Wait for the client to release this channel without sending SFTP_VERSION.
			io.Copy(io.Discard, stream)
		}
		// An accepted channel closed before SFTP_VERSION is a transient failure.
		return
	}
	request.Reply(true, nil)
	server := sftp.NewRequestServer(stream, sftp.InMemHandler())
	defer server.Close()
	_ = server.Serve()
}

// The desktop fixture reads the RFB banner before this check and echoes input afterwards.
func (f *fileServiceFixture) check(t *testing.T, ctx context.Context, s *session) {
	t.Helper()
	if f.attempts.Load() != 0 {
		t.Fatal("requested SFTP before the desktop was ready")
	}
	first, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	if f.first == "location" {
		if got := s.openFiles(first); got.State != "ready" || got.Location != nil || first.Err() == nil {
			t.Fatalf("expected working SFTP after metadata timeout, got %+v", got)
		}
		ping := make(chan error, 1)
		go func() {
			ok, err := s.ping()
			if !ok && err == nil {
				err = io.ErrNoProgress
			}
			ping <- err
		}()
		select {
		case err := <-ping:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("pending location request blocked keepalive")
		}
		if _, err := s.list("/"); err != nil {
			t.Fatal(err)
		}
		return
	}
	if got := s.openFiles(first); got.State != f.first {
		t.Fatalf("initial file service: %+v, want %s", got, f.first)
	}
	select {
	case <-f.closed:
	case <-ctx.Done():
		t.Fatal("SFTP channel remained open after initialization failed")
	}

	if f.first == "denied" {
		if got := s.openFiles(ctx); got.State != "denied" || f.attempts.Load() != 1 {
			t.Fatalf("retried a denied subsystem: %+v, attempts=%d", got, f.attempts.Load())
		}
		return
	}
	for range 2 {
		if got := s.openFiles(ctx); got.State != "ready" || f.attempts.Load() != 2 {
			t.Fatalf("retry or reuse: %+v, attempts=%d", got, f.attempts.Load())
		}
	}
	if _, err := (&Desktop{current: s}).List("/"); err != nil {
		t.Fatalf("list after retry: %v", err)
	}
}
