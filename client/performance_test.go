package main

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

func TestMeasuredConnCountsVNCBytes(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	s := &session{started: time.Now()}
	conn := &measuredConn{Conn: local, session: s}
	done := make(chan error, 1)
	go func() {
		if _, err := remote.Write([]byte("frame")); err != nil {
			done <- err
			return
		}
		_, err := io.ReadFull(remote, make([]byte, 3))
		done <- err
	}()
	if _, err := io.ReadFull(conn, make([]byte, 5)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("key")); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if s.received.Load() != 5 || s.sent.Load() != 3 {
		t.Fatalf("received=%d sent=%d", s.received.Load(), s.sent.Load())
	}
}

func TestPerformanceRejectsOldConnectionAndExpiresRTT(t *testing.T) {
	now := time.Now()
	s := &session{id: "new", ctx: context.Background(), started: now.Add(-time.Second), rtt: 12 * time.Millisecond, rttAt: now}
	s.received.Store(123)
	d := &Desktop{current: s}
	if _, err := d.Performance("old"); err == nil {
		t.Fatal("returned metrics for a different connection")
	}
	p := s.performance(now)
	if p.ElapsedSeconds != 1 || p.ReceivedBytes != 123 || p.RTTMillis == nil || *p.RTTMillis != 12 {
		t.Fatalf("unexpected sample: %+v", p)
	}
	if p := s.performance(now.Add(16 * time.Second)); p.RTTMillis != nil {
		t.Fatal("reported a stale RTT")
	}
	s.rttAt = time.Time{}
	if p := s.performance(now); p.RTTMillis != nil {
		t.Fatal("reported an RTT before the first successful probe")
	}
}

func TestRollingRTTUsesSuccessfulProbesOnce(t *testing.T) {
	now := time.Now()
	s := &session{}
	for i, delay := range []time.Duration{100, 8, 16, 4, 6} {
		s.recordRTT(now.Add(time.Duration(i)*5*time.Second-time.Minute), delay*time.Millisecond)
	}
	p := s.performance(now)
	if *p.RTTMedianMillis != 7 || *p.RTTMaxMillis != 16 {
		t.Fatalf("unexpected rolling RTT: %+v", p)
	}
	if p := s.performance(now.Add(time.Minute)); p.RTTMedianMillis != nil || p.RTTMaxMillis != nil {
		t.Fatal("expired window still has RTT statistics")
	}
}
