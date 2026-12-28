package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type session struct {
	screenOnly         atomic.Bool
	notifyConfirmation func(string)
	id                 string
	started            time.Time
	received           atomic.Int64
	sent               atomic.Int64
	rttMu              sync.RWMutex
	rtt                time.Duration
	rttAt              time.Time
	rttHistory         []rttSample
	ssh                *ssh.Client
	pingChannel        ssh.Channel
	requestDone        chan struct{}
	failure            string
	unlock             *desktopUnlock
	globalMu           sync.Mutex // SSH global requests requiring replies share a single response queue.
	filesMu            sync.Mutex
	openingSFTP        atomic.Bool
	files              *sftp.Client
	fileService        FileService
	bridge             *http.Server
	ctx                context.Context
	cancel             context.CancelFunc
	closing            sync.Once
	networkLost        bool // Set once during close and read after closing.Do returns.
	transfer           atomic.Pointer[activeTransfer]
	paste              atomic.Pointer[clipboardSelection]
	retry              *transferBatch // Only accessed by the active transfer.
}

func openSession(p Profile) (*session, string, error) {
	return openSessionWithConfirmation(context.Background(), p, nil)
}

func openSessionWithConfirmation(dial context.Context, p Profile, notify func(string)) (*session, string, error) {
	p = p.withDefaults()
	ctx, cancel := context.WithCancel(context.Background())
	if err := p.validateTransport(); err != nil {
		cancel()
		return nil, "", err
	}
	if p.Transport == "vnc" {
		raw, err := (&net.Dialer{Timeout: sshTimeout}).DialContext(ctx, "tcp", net.JoinHostPort(strings.Trim(p.Host, "[]"), strconv.Itoa(p.Port)))
		if err != nil {
			cancel()
			return nil, "", fmt.Errorf("连接 VNC: %w", err)
		}
		s := &session{id: rand.Text(), started: time.Now(), ctx: ctx, cancel: cancel}
		url, err := s.startBridge(&directVNCConn{Conn: raw, session: s})
		if err != nil {
			raw.Close()
			s.close()
			return nil, "", err
		}
		// Also close an unclaimed desktop stream when its window closes.
		context.AfterFunc(ctx, func() { raw.Close() })
		return s, url, nil
	}
	var fingerprint string
	client, err := p.dialVerified(ctx, &fingerprint)
	if err != nil {
		cancel()
		return nil, "", err
	}
	s := &session{id: rand.Text(), started: time.Now(), ctx: ctx, cancel: cancel, ssh: client}
	stopDial := context.AfterFunc(dial, func() { client.Close() })
	defer stopDial()
	if p.Transport == "subsystem" {
		s.notifyConfirmation = notify
		if err := s.confirmDesktop(p); err != nil {
			s.close()
			return nil, "", err
		}
	}
	if p.Transport == "subsystem" && p.launchKey == nil && !s.screenOnly.Load() {
		target := p
		target.SSHPassword, target.VNCPassword = "", ""
		s.unlock = &desktopUnlock{target: target, fingerprint: fingerprint}
	}
	rawVNC, err := s.openDesktop(ctx, p)
	if err != nil {
		s.close()
		code := s.desktopFailure()
		if code == "" {
			code = "SVNC-3001"
		}
		return nil, "", p.connectionFailure(code, err)
	}
	s.pingChannel, _ = rawVNC.(ssh.Channel)
	url, err := s.startBridge(rawVNC)
	if err != nil {
		s.close()
		return nil, "", err
	}
	go func() {
		client.Wait()
		s.close()
	}()
	go s.keepAlive()
	return s, url, nil
}

// Only monitor the remote TCP stream. A WebView closing its local WebSocket
// can also cause a network error in either direction of the bridge.
type directVNCConn struct {
	net.Conn
	session *session
}

func (c *directVNCConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		c.session.closeWithError(err)
	}
	return n, err
}

func (c *directVNCConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if err != nil {
		c.session.closeWithError(err)
	}
	return n, err
}

func isNetworkError(err error) bool {
	var networkErr net.Error
	return !errors.Is(err, net.ErrClosed) && (errors.As(err, &networkErr) || errors.Is(err, io.ErrUnexpectedEOF))
}

func (s *session) close() { s.closeWithError(nil) }

func (s *session) closeWithError(err error) {
	s.closing.Do(func() {
		s.networkLost = isNetworkError(err)
		s.cancel()
		if s.ssh != nil {
			s.ssh.Close()
			// SSH channels can report EOF before the transport publishes its
			// error. Close first so Wait also completes for a channel-only EOF.
			s.networkLost = s.networkLost || isNetworkError(s.ssh.Wait())
		}
		s.filesMu.Lock()
		files := s.files
		s.filesMu.Unlock()
		if files != nil {
			files.Close()
		}
		if s.bridge != nil {
			s.bridge.Close()
		}
	})
}

func (s *session) ping() (bool, error) {
	// A stalled location request holds SSH's global reply queue. The
	// desktop channel has its own queue. Even a rejection proves liveness.
	if !s.globalMu.TryLock() {
		if s.pingChannel != nil {
			_, err := s.pingChannel.SendRequest("keepalive@openssh.com", true, nil)
			return err == nil, err
		}
		_, _, err := s.ssh.SendRequest("keepalive@openssh.com", false, nil)
		return false, err
	}
	defer s.globalMu.Unlock()
	// OpenSSH may reject the extension. Its reply still measures a round trip.
	_, _, err := s.ssh.SendRequest("keepalive@openssh.com", true, nil)
	return err == nil, err
}

func (s *session) keepAlive() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		start := time.Now()
		timer := time.AfterFunc(sshTimeout, func() { s.closeWithError(context.DeadlineExceeded) })
		ok, err := s.ping()
		timer.Stop()
		if err != nil {
			s.closeWithError(err)
			return
		}
		if ok {
			now := time.Now()
			s.recordRTT(now, now.Sub(start))
		}
		// Probe every five seconds when idle, once per second during a transfer.
		for range 5 {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
			}
			if s.transfer.Load() != nil {
				break
			}
		}
	}
}

func (s *session) startBridge(rawVNC io.ReadWriteCloser) (string, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("打开本机 VNC 桥接: %w", err)
	}
	token := rand.Text()
	address := listener.Addr().String()
	var attached atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /rfb/"+token, func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		// WebView2 serves the bundled page at http://mygo.localhost;
		// WKWebView can serialize its bundled custom-scheme origin as null.
		if r.Host != address || (origin != "mygo://localhost" && origin != "http://mygo.localhost" && origin != "null") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if !attached.CompareAndSwap(false, true) {
			http.Error(w, "VNC session already in use", http.StatusConflict)
			return
		}
		s.serveVNC(w, r, rawVNC)
	})
	s.bridge = &http.Server{Handler: mux, ReadHeaderTimeout: 4 * time.Second}
	go func() { s.bridge.Serve(listener) }()
	return "ws://" + address + "/rfb/" + token, nil
}

func (s *session) serveVNC(w http.ResponseWriter, r *http.Request, rawVNC io.ReadWriteCloser) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Origin and session token were checked before upgrading.
	})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	vnc := &measuredConn{Conn: rawVNC, session: s}
	defer vnc.Close()
	stop := context.AfterFunc(ctx, func() { vnc.Close() })
	defer stop()
	ws := websocket.NetConn(ctx, conn, websocket.MessageBinary)
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(vnc, ws)
		s.waitForExplicitLock()
		done <- err
		vnc.Close()
	}()
	_, err = io.Copy(ws, vnc)
	s.waitForExplicitLock()
	if err == nil || errors.Is(err, net.ErrClosed) {
		conn.Close(websocket.StatusNormalClosure, "")
	}
	cancel()
	<-done
}

func (s *session) openDesktop(ctx context.Context, p Profile) (io.ReadWriteCloser, error) {
	if p.Transport != "subsystem" {
		host := p.VNCHost
		if host == "" {
			host = "127.0.0.1"
		}
		target := net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(p.VNCPort))
		return s.ssh.DialContext(ctx, "tcp", target)
	}
	ctx, cancel := context.WithTimeout(ctx, sshTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { s.ssh.Close() })
	defer stop()
	channel, requests, err := s.ssh.OpenChannel("session", nil)
	if err != nil {
		return nil, fmt.Errorf("打开桌面通道: %w", err)
	}
	s.requestDone = make(chan struct{})
	go func() {
		defer close(s.requestDone)
		s.desktopRequests(requests)
	}()
	ok, err := channel.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"vnc"}))
	if !stop() || ctx.Err() != nil {
		channel.Close()
		return nil, ctx.Err()
	}
	if err != nil || !ok {
		channel.Close()
		if err != nil {
			return nil, fmt.Errorf("打开 VNC subsystem: %w", err)
		}
		return nil, errors.New("服务端拒绝 VNC subsystem；旧 Agent 可选择 VNC 协议并启用 SSH 隧道")
	}
	return channel, nil
}

func (s *session) confirmationStatus(value string) {
	switch value {
	case "view":
		s.screenOnly.Store(true)
	case "control", "15", "30", "60":
	default:
		return
	}
	if s.notifyConfirmation != nil {
		s.notifyConfirmation(value)
	}
}

func (s *session) confirmDesktop(p Profile) error {
	seconds, found := strings.CutPrefix(string(s.ssh.ServerVersion()), "SSH-2.0-JumpVNC_confirm_")
	if !found {
		return nil
	}
	if seconds != "15" && seconds != "30" && seconds != "60" {
		return p.connectionFailure("SVNC-5003", errors.New("unsupported confirmation timeout"))
	}
	s.confirmationStatus(seconds)
	n, _ := strconv.Atoi(seconds)
	timer := time.AfterFunc(time.Duration(n+5)*time.Second, func() { s.ssh.Close() })
	defer timer.Stop()
	ok, reply, err := s.ssh.SendRequest("svnc-confirm@jumpvnc", true, nil)
	if err != nil || !ok {
		return p.connectionFailure("SVNC-5003", errors.New("confirmation unavailable"))
	}
	switch result := string(reply); result {
	case "view", "control":
		s.confirmationStatus(result)
		return nil
	case "SVNC-5001", "SVNC-5002", "SVNC-5003", "SVNC-5004":
		return p.connectionFailure(result, errors.New(result))
	default:
		return p.connectionFailure("SVNC-5003", errors.New("invalid confirmation response"))
	}
}
