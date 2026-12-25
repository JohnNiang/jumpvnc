package main

import (
	"context"
	"io"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

const (
	sftpBlock = 32 << 10
	maxReads  = 64 // Match pkg/sftp's maximum on fast paths.
)

// A batch has one copy loop. Only the desktop bridge touches the two
// atomic fields concurrently. Retries and new sessions start afresh.
type transferPacer struct {
	pending, response    atomic.Int64
	sampled, since, next time.Time
	delivered, rate      int64 // completed bytes this interval, target bytes/s (0 = unlimited)
	busy, healthy        int
	window, blockSize    int
}

func (p *transferPacer) observe(s *session) {
	s.rttMu.RLock()
	defer s.rttMu.RUnlock()
	if p.since.IsZero() {
		p.since, p.sampled = time.Now(), s.rttAt
		if p.window == 0 {
			p.window, p.blockSize = 4, sftpBlock
		}
		return
	}
	if !s.rttAt.After(p.sampled) {
		return
	}
	p.sampled = s.rttAt
	base := s.rtt
	for _, sample := range s.rttHistory {
		base = min(base, sample.delay)
	}
	now := time.Now()
	elapsed := now.Sub(p.since)
	if elapsed < 500*time.Millisecond {
		return
	}
	speed := int64(float64(p.delivered) / elapsed.Seconds())
	p.since, p.delivered = now, 0
	response := time.Duration(p.response.Swap(0))
	if speed == 0 {
		p.busy, p.healthy = 0, 0
		return
	}
	p.adjust(speed, base, s.rtt, response)
}

func (p *transferPacer) adjust(speed int64, base, rtt, response time.Duration) {
	margin := max(35*time.Millisecond, base/2)
	excess := rtt - base
	if excess > margin || (response > base+margin && excess > margin/4) {
		p.healthy = 0
		p.busy++
		// React immediately to severe queueing, otherwise require two probes.
		if p.busy >= 2 || max(rtt, response) > base+2*margin {
			if p.rate > 0 {
				speed = min(speed, p.rate)
			}
			p.rate = max(8<<10, speed*7/10)
			p.busy = 0
		}
	} else {
		p.busy = 0
		p.healthy++
		if p.rate == 0 {
			// Do not build up a long read queue just because the link is idle.
			bdp := float64(speed) * base.Seconds() / sftpBlock
			p.window = min(maxReads, p.window*2, 3+int(1.5*bdp))
		} else if p.healthy >= 2 {
			p.rate += p.rate / 5
			if p.rate > speed*3/2 && p.blockSize == sftpBlock {
				p.rate = 0
			}
		}
	}
	if p.rate > 0 {
		// Keep individual packets small on slow links without spending the
		// entire interval waiting for an acknowledgement on long paths.
		budget := 40*time.Millisecond + min(base/2, 40*time.Millisecond)
		p.blockSize = int(max(1024, min(sftpBlock, p.rate*int64(budget)/int64(time.Second))))
		p.window = min(maxReads, 2+int(float64(p.rate)*base.Seconds()/float64(p.blockSize)))
	}
}

// Charge before issuing a read or write. Time spent in I/O already counts
// against the interval. Never bank more than one block while idle.
func (p *transferPacer) wait(ctx context.Context, size int) error {
	if err := ctx.Err(); err != nil || p.rate == 0 {
		return err
	}
	now := time.Now()
	if delay := p.next.Sub(now); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			now = p.next
		}
	}
	p.next = now.Add(time.Second * time.Duration(size) / time.Duration(p.rate))
	return ctx.Err()
}

// io.Copy invokes sftp.File.WriteTo, which can fill the SSH connection with
// speculative reads before a throttled destination sees the first byte.
// Issue only a bounded window, then commit in file order. Uploads stay serial.
func (p *transferPacer) copy(ctx context.Context, s *session, dst io.Writer, src io.ReaderAt, upload bool, total int64) error {
	if total < 0 || total == math.MaxInt64 {
		return errUnsupportedEntry
	}
	// Exclude time spent in a conflict dialog between files.
	if time.Since(p.since) > 3*time.Second {
		p.since, p.delivered = time.Time{}, 0
		p.busy, p.healthy = 0, 0
	}
	type block struct {
		buf  [sftpBlock]byte
		n    int
		err  error
		done chan struct{}
	}
	queue := make(chan *block, maxReads)
	var spare *block
	var pending sync.WaitGroup
	defer pending.Wait()
	var offset int64
	// Read one extra byte to detect a growing file.
	end := total + 1
	for offset < end || len(queue) > 0 {
		p.observe(s)
		window := p.window
		if upload {
			window = 1
		}
		for len(queue) < window && offset < end {
			size := int(min(int64(p.blockSize), end-offset))
			if err := p.wait(ctx, size); err != nil {
				return err
			}
			b := spare
			spare = nil
			if b == nil {
				b = &block{done: make(chan struct{}, 1)}
			}
			pos := offset
			read := func() {
				b.n, b.err = src.ReadAt(b.buf[:size], pos)
				b.done <- struct{}{}
			}
			if upload || end <= int64(size) {
				read()
			} else {
				pending.Go(read)
			}
			queue <- b
			offset += int64(size)
		}
		b := <-queue
		<-b.done
		if b.err != nil && b.err != io.EOF {
			return b.err
		}
		if b.n > 0 {
			n, err := dst.Write(b.buf[:b.n])
			p.delivered += int64(n)
			if err != nil {
				return err
			}
			if n != b.n {
				return io.ErrShortWrite
			}
		}
		if b.err == io.EOF {
			return nil
		}
		spare = b
	}
	return nil
}
