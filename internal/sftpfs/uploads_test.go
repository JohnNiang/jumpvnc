package sftpfs

import (
	"crypto/rand"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pkg/sftp"

	"github.com/jumpserver/jumpvnc/internal/config"
)

func uploadSession(t *testing.T, fs *Filesystem) (*sftp.Client, func()) {
	t.Helper()
	client, remote := net.Pipe()
	handlers, endSession := fs.Handlers(slog.New(slog.DiscardHandler))
	server := sftp.NewRequestServer(remote, handlers)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer endSession()
		defer server.Close()
		_ = server.Serve()
	}()
	files, err := sftp.NewClientPipe(client, client)
	if err != nil {
		t.Fatal(err)
	}
	return files, func() {
		// Drop the transport without sending CLOSE for outstanding handles.
		client.Close()
		<-done
	}
}

func stageUpload(t *testing.T, c *sftp.Client, name string) *sftp.File {
	t.Helper()
	f, err := c.OpenFile("/"+name, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(f, "partial"); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestUploadCleanupAfterSessionEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := t.TempDir()
		fs, err := Open(config.SFTP{Root: root, Mode: "read_write", MaxFileSizeMiB: 1, MaxHandles: 8})
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		c, disconnect := uploadSession(t, fs)
		defer disconnect()
		temp := func() string { return ".jumpvnc-upload-" + rand.Text() }
		partial, closed, committed, canceled := temp(), temp(), temp(), temp()
		// Even a matching name is not a Viewer upload without exclusive creation.
		ordinary := temp()
		file, err := c.Create("/" + ordinary)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		stageUpload(t, c, partial)
		for _, name := range []string{closed, committed, canceled, ".jumpvnc-upload-not-a-token", "ordinary"} {
			if err := stageUpload(t, c, name).Close(); err != nil {
				t.Fatal(err)
			}
		}
		if err := c.Rename("/"+committed, "/done"); err != nil {
			t.Fatal(err)
		}
		if err := c.Remove("/" + canceled); err != nil {
			t.Fatal(err)
		}
		check := func(name string, present bool) {
			t.Helper()
			_, err := os.Stat(filepath.Join(root, name))
			if present && err != nil || !present && !os.IsNotExist(err) {
				t.Fatalf("%s: expected present=%v, got %v", name, present, err)
			}
		}
		check(canceled, false)
		if got := len(fs.uploads); got != 2 {
			t.Fatalf("tracked %d files, want only the open and not-yet-renamed uploads", got)
		}
		time.Sleep(6 * time.Minute)
		check(partial, true)
		check(closed, true)
		disconnect()
		time.Sleep(4*time.Minute + 59*time.Second)
		check(partial, true)
		check(closed, true)
		other, stop := uploadSession(t, fs)
		defer stop()
		active := temp()
		stageUpload(t, other, active)
		time.Sleep(time.Second)
		synctest.Wait()
		check(partial, false)
		check(closed, false)
		if len(fs.uploads) != 1 || fs.uploads[uploadKey(active)] == nil {
			t.Fatal("cleanup should leave only the new session's upload registered")
		}
		for _, name := range []string{active, "done", ".jumpvnc-upload-not-a-token", "ordinary", ordinary} {
			check(name, true)
		}
	})
}

func TestUploadCleanupStopsOnShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := t.TempDir()
		fs, err := Open(config.SFTP{Root: root, Mode: "write_only", MaxFileSizeMiB: 1, MaxHandles: 8})
		if err != nil {
			t.Fatal(err)
		}
		c, disconnect := uploadSession(t, fs)
		defer disconnect()
		name := ".jumpvnc-upload-" + rand.Text()
		if err := stageUpload(t, c, name).Close(); err != nil {
			t.Fatal(err)
		}
		if len(fs.uploads) != 1 {
			t.Fatal("write-only upload was not tracked")
		}
		disconnect()
		start := time.Now()
		if err := fs.Close(); err != nil {
			t.Fatal(err)
		}
		if len(fs.uploads) != 0 || time.Since(start) != 0 {
			t.Fatal("shutdown should discard pending cleanup without waiting")
		}
		time.Sleep(6 * time.Minute)
		synctest.Wait()
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	})
}

func TestUploadCleanupPreservesReusedPaths(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := t.TempDir()
		fs, err := Open(config.SFTP{Root: root, Mode: "read_write", MaxFileSizeMiB: 1, MaxHandles: 8})
		if err != nil {
			t.Fatal(err)
		}
		defer fs.Close()
		c, disconnect := uploadSession(t, fs)
		defer disconnect()
		stage := func() string {
			name := ".jumpvnc-upload-" + rand.Text()
			if err := stageUpload(t, c, name).Close(); err != nil {
				t.Fatal(err)
			}
			return name
		}
		replaced, modified, reopened := stage(), stage(), stage()
		disconnect()
		if err := os.Rename(filepath.Join(root, replaced), filepath.Join(root, "moved")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, replaced), []byte("another"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, modified), []byte("updated content"), 0600); err != nil {
			t.Fatal(err)
		}
		other, stop := uploadSession(t, fs)
		defer stop()
		path := "/" + reopened
		if runtime.GOOS == "windows" {
			path = strings.ToLower(path)
		}
		f, err := other.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		for name, want := range map[string]string{replaced: "another", modified: "updated content", reopened: "partial", "moved": "partial"} {
			if data, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(data) != want {
				t.Fatalf("%s: got %q, %v, want %q", name, data, err, want)
			}
		}
	})
}
