package main

import (
	"errors"
	"io"
	"slices"
	"time"
)

type rttSample struct {
	at    time.Time
	delay time.Duration
}

func (s *session) recordRTT(now time.Time, delay time.Duration) {
	s.rttMu.Lock()
	defer s.rttMu.Unlock()
	s.rttAt, s.rtt = now, delay
	for len(s.rttHistory) > 0 && now.Sub(s.rttHistory[0].at) >= time.Minute {
		s.rttHistory = s.rttHistory[1:]
	}
	s.rttHistory = append(s.rttHistory, rttSample{now, delay})
}

type Performance struct {
	RTTMedianMillis *float64 `json:"rttMedianMillis"`
	RTTMaxMillis    *float64 `json:"rttMaxMillis"`
	ID              string   `json:"id"`
	ElapsedSeconds  float64  `json:"elapsedSeconds"`
	ReceivedBytes   int64    `json:"receivedBytes"`
	SentBytes       int64    `json:"sentBytes"`
	RTTMillis       *float64 `json:"rttMillis"`
}

// Performance only counts the VNC channel, excluding SFTP and SSH overhead.
func (d *Desktop) Performance(id string) (Performance, error) {
	s, err := d.active()
	if err != nil {
		return Performance{}, err
	}
	if s.id != id {
		return Performance{}, errors.New("连接已更换")
	}
	return s.performance(time.Now()), nil
}

func (s *session) performance(now time.Time) Performance {
	p := Performance{
		ID: s.id, ElapsedSeconds: now.Sub(s.started).Seconds(),
		ReceivedBytes: s.received.Load(), SentBytes: s.sent.Load(),
	}
	s.rttMu.RLock()
	defer s.rttMu.RUnlock()
	if !s.rttAt.IsZero() && now.Sub(s.rttAt) <= 15*time.Second {
		millis := float64(s.rtt) / float64(time.Millisecond)
		p.RTTMillis = &millis
	}
	var delays []float64
	for _, sample := range s.rttHistory {
		if now.Sub(sample.at) < time.Minute {
			delays = append(delays, float64(sample.delay)/float64(time.Millisecond))
		}
	}
	if n := len(delays); n > 0 {
		slices.Sort(delays)
		median := (delays[(n-1)/2] + delays[n/2]) / 2
		p.RTTMedianMillis, p.RTTMaxMillis = &median, &delays[n-1]
	}
	return p
}

type measuredConn struct {
	Conn    io.ReadWriteCloser
	session *session
}

func (c *measuredConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.session.received.Add(int64(n))
	if a := c.session.transfer.Load(); a != nil && n > 0 {
		if start := a.pending.Swap(0); start != 0 {
			wait := int64(time.Since(c.session.started)) - start
			if wait > a.response.Load() {
				a.response.Store(wait)
			}
		}
	}
	return n, err
}

func (c *measuredConn) Write(p []byte) (int, error) {
	// The next inbound bytes need not be a reply to this input. Use the
	// interval only as a hint alongside SSH latency, never on its own.
	if a := c.session.transfer.Load(); a != nil && len(p) > 0 {
		a.pending.CompareAndSwap(0, int64(time.Since(c.session.started)))
	}
	n, err := c.Conn.Write(p)
	c.session.sent.Add(int64(n))
	return n, err
}

func (c *measuredConn) Close() error { return c.Conn.Close() }
