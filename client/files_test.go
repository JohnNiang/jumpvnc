package main

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/pkg/sftp"
)

func TestParseFileLocation(t *testing.T) {
	legacy := parseFileLocation([]byte(`{"root":"/home/user","home":true}`))
	if legacy == nil || legacy.Root != "/home/user" || !legacy.Home || legacy.Permissions != nil {
		t.Fatalf("unexpected legacy location: %+v", legacy)
	}
	for _, data := range []string{
		`{"permissions":{"upload":false,"download":true}}`,
		`{"root":"bad\npath","home":true,"permissions":{"upload":false,"download":true}}`,
	} {
		location := parseFileLocation([]byte(data))
		if location == nil || location.Root != "" || location.Home || location.Permissions == nil ||
			*location.Permissions != (FilePermissions{Download: true}) {
			t.Errorf("expected download-only permissions without a path for %s", data)
		}
	}
	for _, data := range []string{`{}`, `{"root":"bad\npath"}`, `{"permissions":`} {
		if parseFileLocation([]byte(data)) != nil {
			t.Errorf("accepted invalid location: %s", data)
		}
	}
}

func uploadTestSession(t *testing.T, handlers sftp.Handlers) *session {
	t.Helper()
	local, remote := net.Pipe()
	server := sftp.NewRequestServer(remote, handlers)
	go func() { _ = server.Serve() }()
	t.Cleanup(func() { _ = server.Close() })
	files, err := sftp.NewClientPipe(local, local)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = files.Close() })
	return &session{ctx: t.Context(), files: files}
}

func TestCancelUploadBatch(t *testing.T) {
	s := uploadTestSession(t, sftp.InMemHandler())
	files := s.files
	dir := t.TempDir()
	var paths []string
	for _, name := range []string{"first.txt", "second.bin", "third.txt"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, 65536), 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	for _, atEnd := range []bool{false, true} {
		var id string
		result, err := s.uploadFiles(t.Context(), paths, "/", func(p Progress) {
			if id == "" {
				id = p.UploadID
			}
			if id == "" || id != p.UploadID {
				t.Fatal("expected a stable batch ID")
			}
			if p.Name == "second.bin" && (p.Done == p.Total) == atEnd {
				s.cancelUpload(id)
			}
		})
		if err != nil || !result.Canceled || result.Count != 1 {
			t.Fatalf("cancel (at end %v): %+v, %v", atEnd, result, err)
		}
		entries, err := files.ReadDir("/")
		if err != nil || len(entries) != 1 || entries[0].Name() != "first.txt" {
			t.Fatalf("expected only the completed file, got %v, %v", entries, err)
		}
		// A delayed cancel must not stop the next upload in the same tab.
		result, err = s.uploadFiles(t.Context(), paths[1:2], "/", func(Progress) { s.cancelUpload(id) })
		if err != nil || result.Canceled || result.Count != 1 {
			t.Fatalf("retry: %+v, %v", result, err)
		}
		for _, name := range []string{"/first.txt", "/second.bin"} {
			if err := files.Remove(name); err != nil {
				t.Fatal(err)
			}
		}
	}
}

type denyCleanup struct{ sftp.FileCmder }

func (h denyCleanup) Filecmd(r *sftp.Request) error {
	if r.Method == "Remove" {
		return os.ErrPermission
	}
	return h.FileCmder.Filecmd(r)
}

func TestUploadCancelReportsCleanupFailure(t *testing.T) {
	handlers := sftp.InMemHandler()
	handlers.FileCmd = denyCleanup{handlers.FileCmd}
	s := uploadTestSession(t, handlers)
	p := filepath.Join(t.TempDir(), "cancel.txt")
	if err := os.WriteFile(p, []byte("cancel"), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := s.uploadFiles(t.Context(), []string{p}, "/", func(p Progress) { s.cancelUpload(p.UploadID) })
	if err == nil || result.Canceled || result.Count != 0 {
		t.Fatalf("cleanup failure was not reported: %+v, %v", result, err)
	}
}
