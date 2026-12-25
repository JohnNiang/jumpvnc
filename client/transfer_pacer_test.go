package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type rejectingKeepalive struct{ ssh.Conn }

func (rejectingKeepalive) SendRequest(string, bool, []byte) (bool, []byte, error) {
	return false, nil, nil
}

func TestTransferKeepaliveCadence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s := &session{ctx: ctx, ssh: &ssh.Client{Conn: rejectingKeepalive{}}}
		go s.keepAlive()
		check := func(seconds, probes int) {
			t.Helper()
			time.Sleep(time.Duration(seconds) * time.Second)
			synctest.Wait()
			s.rttMu.RLock()
			defer s.rttMu.RUnlock()
			if got := len(s.rttHistory); got != probes {
				t.Fatalf("got %d RTT samples, want %d", got, probes)
			}
		}
		check(3, 1)
		s.transfer.Store(&activeTransfer{})
		check(3, 4)
		s.transfer.Store(nil)
		check(4, 4)
		check(1, 5)
	})
}

func TestTransferPacerUsesFreshNetworkSamples(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const base = 90 * time.Millisecond
		const speed = 400 << 10
		s := &session{}
		s.recordRTT(time.Now(), base)
		p := &transferPacer{}
		p.observe(s)
		sample := func(extra, response time.Duration) {
			time.Sleep(time.Second)
			p.delivered = speed
			p.response.Store(int64(response))
			s.recordRTT(time.Now(), base+extra)
			p.observe(s)
		}
		// Static desktop, or a slow frame on an otherwise healthy connection.
		sample(0, time.Second)
		sample(0, time.Second)
		sample(50*time.Millisecond, 0)
		p.observe(s)
		if p.rate != 0 {
			t.Fatal("throttled on an isolated spike, a stale sample or desktop inactivity")
		}
		sample(0, 0)
		// Smaller but persistent RTT increases with slow desktop responses.
		for range 2 {
			sample(20*time.Millisecond, 170*time.Millisecond)
		}
		limited := p.rate
		if limited != speed*7/10 || p.blockSize >= sftpBlock || p.window >= 8 {
			t.Fatalf("rate=%d, block=%d, window=%d", limited, p.blockSize, p.window)
		}
		sample(0, 0)
		if p.rate != limited {
			t.Fatal("resumed after a single good sample")
		}
		sample(0, 0)
		if p.rate <= limited || p.rate >= speed {
			t.Fatalf("expected gradual recovery, got %d", p.rate)
		}
		for range 10 {
			sample(0, 0)
		}
		if p.rate != 0 {
			t.Fatal("remained capped after recovery")
		}
	})
}

func TestTransferPacerWaitCountsIOAndCanBeCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &transferPacer{rate: 100000}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		if err := p.wait(ctx, 4000); err != nil {
			t.Fatal(err)
		}
		time.Sleep(25 * time.Millisecond)
		if err := p.wait(ctx, 4000); err != nil || time.Since(start) != 40*time.Millisecond {
			t.Fatalf("double-charged I/O time: elapsed=%s err=%v", time.Since(start), err)
		}
		time.AfterFunc(time.Millisecond, cancel)
		if err := p.wait(ctx, 4000); !errors.Is(err, context.Canceled) || time.Since(start) != 41*time.Millisecond {
			t.Fatalf("cancel: elapsed=%s err=%v", time.Since(start), err)
		}
	})
}

func TestPacedCopyDetectsChangedSize(t *testing.T) {
	s := &session{}
	data := make([]byte, 2*sftpBlock)
	for _, size := range []int64{-1, math.MaxInt64, 2*sftpBlock - 1, 2*sftpBlock + 1} {
		err := s.copyFile(t.Context(), io.Discard, bytes.NewReader(data), false, Progress{Total: size}, func(Progress) {})
		if err == nil {
			t.Fatalf("accepted invalid or changed size %d", size)
		}
	}
}

type stalledFile struct {
	started chan int64
	release chan struct{}
}

func (f stalledFile) ReadAt(buf []byte, off int64) (int, error) {
	f.started <- off
	<-f.release
	return len(buf), nil
}

func TestDownloadBoundsOutstandingReadsAndDrainsOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		remote := stalledFile{make(chan int64, maxReads), make(chan struct{})}
		result := make(chan error, 1)
		s := &session{}
		go func() {
			result <- s.copyFile(ctx, io.Discard, remote, false, Progress{Total: 8 << 20}, func(Progress) {})
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		if len(remote.started) != 4 || len(result) != 0 {
			t.Errorf("outstanding reads=%d, returned before drain=%t", len(remote.started), len(result) > 0)
		}
		close(remote.release)
		if err := <-result; !errors.Is(err, context.Canceled) || len(remote.started) != 4 {
			t.Fatalf("reads after cancel=%d, err=%v", len(remote.started), err)
		}
	})
}

func TestTransferRoundTripAcrossReadWindows(t *testing.T) {
	s := uploadTestSession(t, sftp.InMemHandler())
	dir := t.TempDir()
	source, target := filepath.Join(dir, "source"), filepath.Join(dir, "target")
	want := make([]byte, 19*sftpBlock+7)
	for i := range want {
		want[i] = byte(i/sftpBlock + i)
	}
	if err := os.WriteFile(source, want, 0600); err != nil {
		t.Fatal(err)
	}
	for _, batch := range []*transferBatch{
		{upload: true, paths: []string{source}, destination: "/"},
		{paths: []string{"/source"}, destination: target},
	} {
		var last int64
		result, err := s.runTransfer(t.Context(), batch, "", nil, func(p Progress) {
			if p.Done < last || p.Total >= 0 && p.Done > p.Total {
				t.Fatalf("invalid progress: %+v after %d", p, last)
			}
			last = p.Done
		})
		if err != nil || result.Count != 1 || last != int64(len(want)) {
			t.Fatalf("transfer: %+v, %v, last=%d", result, err, last)
		}
	}
	got, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("round trip mismatch: %v", err)
	}
}
