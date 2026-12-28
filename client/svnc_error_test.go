package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"golang.org/x/crypto/ssh"
)

func TestSVNCFailureBoundary(t *testing.T) {
	p := Profile{Transport: "subsystem"}
	cause := fmt.Errorf("secret: %w", context.DeadlineExceeded)
	err := p.connectionFailure("SVNC-1001", cause)
	if !errors.Is(err, context.DeadlineExceeded) || viewerError(err).Error() != "SVNC-1002" {
		t.Fatal(err)
	}
	p.Transport = "forward"
	if viewerError(p.connectionFailure("SVNC-1001", cause)) != cause {
		t.Fatal("changed SSH tunnel")
	}
}

func TestSVNCDesktopFailure(t *testing.T) {
	for _, code := range []string{"SVNC-3001", "SVNC-2002", "SVNC-9999", "SVNC-1001 token=secret"} {
		s := &session{requestDone: make(chan struct{})}
		ch := make(chan *ssh.Request, 1)
		ch <- &ssh.Request{Type: "svnc-error@jumpvnc", Payload: []byte(code)}
		close(ch)
		go func() { defer close(s.requestDone); s.desktopRequests(ch) }()
		want := code
		if code != "SVNC-3001" && code != "SVNC-2002" {
			want = ""
		}
		if got := s.desktopFailure(); got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
}

func TestSVNCViewerAgainstSSH(t *testing.T) {
	setTestHome(t, t.TempDir())
	host := identityFixture(t, "")
	other := identityFixture(t, "")
	for _, code := range []string{"SVNC-1001", "SVNC-1004", "SVNC-2001", "SVNC-2002", "SVNC-2003", "SVNC-3001", "SVNC-3002", "SVNC-5001", "SVNC-5002", "SVNC-5003", "SVNC-5004"} {
		t.Run(code, func(t *testing.T) {
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			p := Profile{Transport: "subsystem", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, User: "fixture", SSHPassword: "fixture-password", launchKey: host.PublicKey()}
			if code == "SVNC-1001" {
				listener.Close()
			} else {
				go func() {
					raw, err := listener.Accept()
					if err != nil {
						return
					}
					defer raw.Close()
					raw.SetDeadline(time.Now().Add(5 * time.Second))
					if code == "SVNC-1004" {
						return
					}
					cfg := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
						if code == "SVNC-2003" || code == "SVNC-2001" {
							return nil, errors.New("denied")
						}
						return nil, nil
					}}
					if code[5] == '5' {
						cfg.ServerVersion = "SSH-2.0-JumpVNC_confirm_15"
					}
					cfg.AddHostKey(host)
					conn, chans, reqs, err := ssh.NewServerConn(raw, cfg)
					if err != nil {
						return
					}
					defer conn.Close()
					if code[5] == '5' {
						req := <-reqs
						if req != nil && req.Type == "svnc-confirm@jumpvnc" {
							req.Reply(true, []byte(code))
						}
						return
					}
					go ssh.DiscardRequests(reqs)
					next, ok := <-chans
					if !ok {
						return
					}
					ch, in, err := next.Accept()
					if err != nil {
						return
					}
					defer ch.Close()
					req := <-in
					if req == nil {
						return
					}
					if code == "SVNC-3001" {
						req.Reply(false, nil)
						return
					}
					req.Reply(true, nil)
					ch.SendRequest("svnc-error@jumpvnc", false, []byte(code))
				}()
			}
			if code == "SVNC-2002" {
				p.launchKey = other.PublicKey()
			}
			d := &Desktop{}
			defer d.Disconnect()
			if code == "SVNC-2001" {
				p.launchKey = nil
				p.TrustHostKey = ssh.FingerprintSHA256(host.PublicKey())
				c, err := d.Connect(p)
				if err != nil || c.Auth == nil || c.Auth.Message != code {
					t.Fatalf("password retry missing: %v, %v", c.Auth, err)
				}
				return
			}
			state := &viewerSession{launch: &jumpServerLaunch{profile: p}, desktop: d}
			v := &Viewer{sessions: map[*mygo.Page]*viewerSession{nil: state}}
			_, err = v.Connect(context.Background(), Profile{})
			if code == "SVNC-3002" && err == nil {
				select {
				case <-d.current.requestDone:
				case <-time.After(5 * time.Second):
					t.Fatal(io.ErrNoProgress)
				}
				_, err = v.Disconnect(context.Background())
			}
			if err == nil || err.Error() != code {
				t.Fatalf("expected %s, got %v", code, err)
			}
		})
	}
}
