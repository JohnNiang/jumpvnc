package main

import (
	"context"
	"errors"
	"io"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type FileService struct {
	State    string        `json:"state"`
	Location *FileLocation `json:"location,omitempty"`
}

var errFileServiceDenied = errors.New("file-service-denied")

// NEC accepts SFTP before opening the asset's subsystem. Its SFTP v3
// response has no dedicated code for a rejected subsystem.
// Match only that exact response, never a directory ACL or a transient failure.
func proxyRejectedSFTP(err error) bool {
	var status *sftp.StatusError
	return errors.As(err, &status) && status.FxCode() == sftp.ErrSSHFxFailure &&
		status.Error() == `sftp: "target rejected sftp subsystem" (SSH_FX_FAILURE)`
}

func (s *session) fileError(err error) error {
	if !proxyRejectedSFTP(err) {
		return err
	}
	s.filesMu.Lock()
	// Keep the published client and location stable for in-flight operations.
	s.fileService.State = "denied"
	s.filesMu.Unlock()
	return errFileServiceDenied
}

// Caller holds filesMu.
func (s *session) fileAccessError() error {
	if s.fileService.State == "denied" {
		return errFileServiceDenied
	}
	if s.files == nil {
		return errors.New("文件传输不可用，桌面连接不受影响")
	}
	return nil
}

// Called only after the desktop is connected. Publish a file client once per
// desktop and remember an explicit denial so reopening the panel cannot retry it.
func (s *session) openFiles(parent context.Context) FileService {
	s.filesMu.Lock()
	defer s.filesMu.Unlock()
	if s.ssh == nil || s.fileService.State == "denied" {
		return FileService{State: "denied"}
	}
	if s.ctx.Err() != nil || parent.Err() != nil {
		return FileService{State: "failed"}
	}
	if s.fileService.State != "" {
		return s.fileService
	}
	ctx, cancel := context.WithTimeout(parent, sshTimeout)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()

	// OpenChannel cannot be canceled until the peer returns a channel.
	// Do not queue more of these requests while one is still outstanding.
	if !s.openingSFTP.CompareAndSwap(false, true) {
		return FileService{State: "timeout"}
	}
	type result struct {
		client *sftp.Client
		state  string
	}
	ready := make(chan result)
	go func() {
		files, state := s.connectSFTP(ctx)
		select {
		case ready <- result{files, state}:
		case <-ctx.Done():
			if files != nil {
				files.Close()
			}
		}
	}()
	select {
	case <-ctx.Done():
		return FileService{State: "timeout"}
	case r := <-ready:
		if ctx.Err() != nil {
			if r.client != nil {
				go r.client.Close()
			}
			return FileService{State: "timeout"}
		}
		if r.client == nil {
			if r.state == "denied" {
				s.fileService = FileService{State: r.state}
			}
			return FileService{State: r.state}
		}
		location := s.lookupFileLocation(ctx)
		if s.ctx.Err() != nil {
			go r.client.Close()
			return FileService{State: "failed"}
		}
		s.files = r.client
		s.fileService = FileService{State: "ready", Location: location}
		return s.fileService
	}
}

func (s *session) connectSFTP(ctx context.Context) (*sftp.Client, string) {
	channel, requests, err := s.ssh.OpenChannel("session", nil)
	s.openingSFTP.Store(false)
	if err != nil {
		var rejected *ssh.OpenChannelError
		if errors.As(err, &rejected) && (rejected.Reason == ssh.Prohibited || rejected.Reason == ssh.UnknownChannelType) {
			return nil, "denied"
		}
		return nil, "failed"
	}
	if ctx.Err() != nil {
		channel.Close()
		return nil, "timeout"
	}
	stop := context.AfterFunc(ctx, func() { channel.Close() })
	defer stop()
	go ssh.DiscardRequests(requests)
	go io.Copy(io.Discard, channel.Stderr())
	ok, err := channel.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"sftp"}))
	if err != nil || !ok {
		channel.Close()
		if err == nil {
			return nil, "denied"
		}
		return nil, "failed"
	}
	files, err := sftp.NewClientPipe(channel, channel)
	if err != nil {
		return nil, "failed"
	}
	if !stop() || ctx.Err() != nil {
		files.Close()
		return nil, "timeout"
	}
	return files, "ready"
}

// The location extension is optional. A slow or older agent can still serve
// files, and a late reply must not change the permissions of another session.
func (s *session) lookupFileLocation(ctx context.Context) *FileLocation {
	result := make(chan *FileLocation, 1)
	go func() {
		s.globalMu.Lock()
		defer s.globalMu.Unlock()
		if ctx.Err() == nil {
			result <- readFileLocation(s.ssh)
		}
	}()
	select {
	case location := <-result:
		return location
	case <-ctx.Done():
		return nil
	}
}
