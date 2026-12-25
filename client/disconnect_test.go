package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo"
	"golang.org/x/crypto/ssh"
)

func TestViewerReconnect(t *testing.T) {
	state := &viewerSession{desktop: &Desktop{}, store: newLibraryStore(t.TempDir()), server: Server{ID: "local"}}
	state.store.initial.Servers = []Server{state.server}
	viewer := &Viewer{sessions: map[*mygo.Page]*viewerSession{nil: state}}
	defer state.desktop.Disconnect()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	p := Profile{Transport: "vnc", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port}
	listener.Close()
	if c, err := viewer.Reconnect(t.Context(), p); err != nil || !c.Retryable || c.ID != "" {
		t.Fatalf("refused dial should be retryable: %+v, %v", c, err)
	}
	if c, err := viewer.Reconnect(t.Context(), Profile{Transport: "vnc"}); err == nil || c.Retryable {
		t.Fatalf("invalid target should stop retries: %+v, %v", c, err)
	}
	state.launch = &jumpServerLaunch{profile: p}
	if c, err := viewer.Reconnect(t.Context(), p); err == nil || c.Retryable {
		t.Fatalf("JumpServer grant must not be retried: %+v, %v", c, err)
	}
}

func TestViewerDisconnectDirectVNC(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reset   bool
		managed bool
		manual  bool
		want    bool
	}{
		{name: "remote reset", reset: true, want: true},
		{name: "remote EOF"},
		{name: "manual disconnect", manual: true},
		{name: "JumpServer grant", reset: true, managed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			state := &viewerSession{desktop: &Desktop{}}
			if tc.managed {
				state.launch = &jumpServerLaunch{}
			}
			viewer := &Viewer{sessions: map[*mygo.Page]*viewerSession{nil: state}}
			defer state.desktop.Disconnect()
			c, err := state.desktop.Connect(Profile{Transport: "vnc", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port})
			if err != nil {
				t.Fatal(err)
			}
			peer, err := listener.AcceptTCP()
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			ws, _, err := websocket.Dial(ctx, c.URL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"mygo://localhost"}}})
			if err != nil {
				t.Fatal(err)
			}
			defer ws.CloseNow()
			if _, err := peer.Write([]byte("RFB 003.008\n")); err != nil {
				t.Fatal(err)
			}
			if _, data, err := ws.Read(ctx); err != nil || string(data) != "RFB 003.008\n" {
				t.Fatalf("VNC banner: %q, %v", data, err)
			}
			if tc.reset {
				if err := peer.SetLinger(0); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.manual {
				peer.Close()
				if _, _, err := ws.Read(ctx); err == nil || ctx.Err() != nil {
					t.Fatalf("expected bridge disconnection, got %v", err)
				}
			}
			if got, err := viewer.Disconnect(ctx); err != nil || got != tc.want {
				t.Fatalf("network loss = %v, %v, want %v", got, err, tc.want)
			}
			if got, err := viewer.Disconnect(ctx); err != nil || got {
				t.Fatalf("stale disconnect result: %v, %v", got, err)
			}
		})
	}
}

// SSH can close the desktop channel before Wait publishes the transport error.
type disconnectSSH struct {
	ssh.Conn
	closed chan struct{}
	cause  error
}

func (c *disconnectSSH) Close() error { close(c.closed); return nil }
func (c *disconnectSSH) Wait() error  { <-c.closed; return c.cause }
func (c *disconnectSSH) SendRequest(string, bool, []byte) (bool, []byte, error) {
	<-c.closed
	return false, nil, io.EOF
}

func TestSSHDisconnectCause(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cause   error
		timeout bool
		want    bool
	}{
		{name: "transport failure after channel EOF", cause: &net.OpError{Op: "read", Err: io.ErrClosedPipe}, want: true},
		{name: "orderly SSH shutdown", cause: io.EOF},
		{name: "local shutdown", cause: &net.OpError{Op: "read", Err: net.ErrClosed}},
		{name: "keepalive timeout", cause: net.ErrClosed, timeout: true, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				transport := &disconnectSSH{closed: make(chan struct{}), cause: tc.cause}
				s := &session{ctx: ctx, cancel: cancel, ssh: &ssh.Client{Conn: transport}}
				if tc.timeout {
					s.keepAlive()
				}
				d := &Desktop{current: s}
				if got := d.disconnect(); got != tc.want {
					t.Fatalf("network loss = %v, want %v", got, tc.want)
				}
			})
		})
	}
}
