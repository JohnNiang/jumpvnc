package main

import (
	"context"
	"errors"
	"net"
)

// Keep the original cause for the trust and credential prompts. Only the
// stable code crosses the viewer bridge after those have been handled.
type svncFailure struct {
	code string
	error
}

func (e *svncFailure) Unwrap() error { return e.error }

func (p Profile) connectionFailure(code string, err error) error {
	var existing *svncFailure
	if p.Transport != "subsystem" || errors.As(err, &existing) {
		return err
	}
	var network net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &network) && network.Timeout() {
		code = "SVNC-1002"
	}
	return &svncFailure{code, err}
}

func viewerError(err error) error {
	var failure *svncFailure
	if errors.As(err, &failure) {
		return errors.New(failure.code)
	}
	return err
}

// Read only after closing the transport. The last request can be queued
// just before the channel EOF, including during NEC's RFB handshake.
func (s *session) desktopFailure() string {
	if s.requestDone != nil {
		<-s.requestDone
	}
	return s.failure
}
