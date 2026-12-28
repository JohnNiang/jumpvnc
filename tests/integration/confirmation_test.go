package integration

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/jumpserver/jumpvnc/internal/config"
	"github.com/jumpserver/jumpvnc/internal/sshgateway"
	"github.com/jumpserver/jumpvnc/internal/vnc"
)

func confirmedGateway(t *testing.T, decision sshgateway.Decision, viewOnly bool) (*ssh.Client, string, ssh.HostKeyCallback) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(file, []byte(testConnectionPassword), 0600); err != nil {
		t.Fatal(err)
	}
	var address, fingerprint string
	client, _, target := startGatewayWithSetup(t, "read_write", func(s *sshgateway.Server) {
		fingerprint = s.HostFingerprint()
		s.Connections.Confirm = func(ctx context.Context, user, addr, mode string, seconds int) sshgateway.Decision {
			if user != "vncuser" || addr == "" || mode != "always" || seconds != 30 {
				t.Error("incorrect confirmation context")
			}
			return decision
		}
		s.SetVNCDialer(func(ctx context.Context) (vnc.Desktop, error) {
			c, err := net.Dial("tcp4", address)
			if err != nil {
				return vnc.Desktop{}, err
			}
			return vnc.Desktop{TCPConn: c.(*net.TCPConn)}, nil
		})
	}, func(c *config.Config) {
		c.SSH.User = "vncuser"
		c.SSH.PasswordFile = file
		c.SSH.AuthorizedKeysFile = ""
		c.VNC.Confirmation = "always"
		c.VNC.ViewOnly = viewOnly
		address = c.VNC.Listen
	})
	if string(client.ServerVersion()) != "SSH-2.0-JumpVNC_confirm_30" {
		t.Fatalf("banner: %s", client.ServerVersion())
	}
	return client, target, func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if ssh.FingerprintSHA256(key) != fingerprint {
			return errors.New("unexpected host key")
		}
		return nil
	}
}

func TestConfirmationGatesDesktopAndFiles(t *testing.T) {
	for _, tc := range []struct {
		decision sshgateway.Decision
		global   bool
		want     sshgateway.Decision
	}{
		{sshgateway.Control, false, sshgateway.Control}, {sshgateway.View, false, sshgateway.View},
		{sshgateway.Control, true, sshgateway.View}, {sshgateway.Rejected, false, sshgateway.Rejected},
		{sshgateway.Unavailable, false, sshgateway.Unavailable}, {sshgateway.Expired, false, sshgateway.Expired},
	} {
		t.Run(string(tc.decision), func(t *testing.T) {
			c, addr, _ := confirmedGateway(t, tc.decision, tc.global)
			if _, err := c.Dial("tcp", addr); err == nil {
				t.Fatal("forward before approval")
			}
			if _, err := sftp.NewClient(c); err == nil {
				t.Fatal("SFTP before approval")
			}
			if ok, _, _ := c.SendRequest("sftp-location@jumpvnc", true, nil); ok {
				t.Fatal("leaked SFTP root")
			}
			ok, reply, err := c.SendRequest("svnc-confirm@jumpvnc", true, nil)
			if err != nil || !ok || string(reply) != string(tc.want) {
				t.Fatalf("reply %q, %v", reply, err)
			}
			if ok, _, _ := c.SendRequest("svnc-confirm@jumpvnc", true, nil); ok {
				t.Fatal("reused approval")
			}
			files, err := sftp.NewClient(c)
			if (err == nil) != (tc.want == sshgateway.Control) {
				t.Fatalf("file access: %v", err)
			}
			if files != nil {
				files.Close()
			}
			ch, requests, err := c.OpenChannel("session", nil)
			if err != nil {
				t.Fatal(err)
			}
			go ssh.DiscardRequests(requests)
			defer ch.Close()
			ok, err = ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"vnc"}))
			if tc.want != sshgateway.View && tc.want != sshgateway.Control {
				if ok {
					t.Fatal("opened rejected desktop")
				}
				return
			}
			if !ok || err != nil {
				t.Fatal(err)
			}
			// The integration worker echoes the agent's mode byte after its greeting.
			var data [13]byte
			if _, err = io.ReadFull(ch, data[:]); err != nil {
				t.Fatal(err)
			}
			mode := byte('C')
			if tc.want == sshgateway.View {
				mode = 'V'
			}
			if data[12] != mode {
				t.Fatalf("received %q", data)
			}
			if _, err = c.Dial("tcp", addr); err == nil {
				t.Fatal("approval reused by another desktop")
			}
		})
	}
}

func TestConfirmedGuacdTicket(t *testing.T) {
	c, addr, verify := confirmedGateway(t, sshgateway.Control, false)
	if ok, _, _ := c.SendRequest("svnc-file-ticket@jumpvnc", true, nil); ok {
		t.Fatal("ticket issued before approval")
	}
	if ok, _, _ := c.SendRequest("svnc-confirm@jumpvnc", true, nil); !ok {
		t.Fatal("confirmation")
	}
	ok, token, err := c.SendRequest("svnc-file-ticket@jumpvnc", true, nil)
	if err != nil || !ok || len(token) == 0 {
		t.Fatal("ticket missing")
	}
	if ok, _, _ := c.SendRequest("svnc-file-ticket@jumpvnc", true, nil); ok {
		t.Fatal("second ticket")
	}
	dial := func() (*ssh.Client, error) {
		return ssh.Dial("tcp4", c.RemoteAddr().String(), &ssh.ClientConfig{User: "vncuser", Auth: []ssh.AuthMethod{ssh.Password(string(token))}, HostKeyCallback: verify, Timeout: time.Second})
	}
	fc, err := dial()
	if err != nil {
		t.Fatal(err)
	}
	defer fc.Close()
	if _, err = fc.Dial("tcp", addr); err == nil {
		t.Fatal("ticket opened display")
	}
	files, err := sftp.NewClient(fc)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	if _, err = files.ReadDir("/"); err != nil {
		t.Fatal(err)
	}
	if duplicate, err := dial(); err == nil {
		duplicate.Close()
		t.Fatal("ticket replay")
	}
	desktop, err := c.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	desktop.Close()
	stopped := make(chan struct{})
	go func() { fc.Wait(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("file access outlived desktop")
	}
}

func TestPendingConfirmationBusyAndCancel(t *testing.T) {
	file := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(file, []byte(testConnectionPassword), 0600); err != nil {
		t.Fatal(err)
	}
	started, cancelled := make(chan struct{}), make(chan struct{})
	var fingerprint string
	c, _, addr := startGatewayWithSetup(t, "read_write", func(s *sshgateway.Server) {
		fingerprint = s.HostFingerprint()
		s.Connections.Confirm = func(ctx context.Context, user, addr, mode string, seconds int) sshgateway.Decision {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return sshgateway.Unavailable
		}
	}, func(cfg *config.Config) {
		cfg.SSH.User = "vncuser"
		cfg.SSH.PasswordFile = file
		cfg.SSH.AuthorizedKeysFile = ""
		cfg.VNC.Confirmation = "interactive"
		cfg.VNC.ConfirmSeconds = 60
	})
	go c.SendRequest("svnc-confirm@jumpvnc", true, nil)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("prompt not started")
	}
	if _, err := c.Dial("tcp", addr); err == nil {
		t.Fatal("pending request opened display")
	}
	if _, err := sftp.NewClient(c); err == nil {
		t.Fatal("pending request opened files")
	}
	other, err := ssh.Dial("tcp4", c.RemoteAddr().String(), &ssh.ClientConfig{
		User: "vncuser", Auth: []ssh.AuthMethod{ssh.Password(testConnectionPassword)}, Timeout: time.Second,
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			if ssh.FingerprintSHA256(k) != fingerprint {
				return errors.New("wrong host")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, result, err := other.SendRequest("svnc-confirm@jumpvnc", true, nil); err != nil || string(result) != "SVNC-5004" {
		t.Fatalf("second request: %s %v", result, err)
	}
	c.Close()
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("prompt not cancelled on disconnect")
	}
}
