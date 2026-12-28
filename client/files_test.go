package main

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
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

type deniedDirectory struct{}

func (deniedDirectory) Filelist(*sftp.Request) (sftp.ListerAt, error) {
	return nil, sftp.ErrSSHFxPermissionDenied
}

func TestListPermissionDenied(t *testing.T) {
	handlers := sftp.InMemHandler()
	handlers.FileList = deniedDirectory{}
	s := uploadTestSession(t, handlers)
	if _, err := s.list("/"); err == nil || err.Error() != "无权访问此目录" {
		t.Fatalf("unexpected directory error: %v", err)
	}
}

// NEC accepts the SSH subsystem and negotiates SFTP before contacting the asset.
type proxyFiles struct {
	sftp.FileLister
	requests atomic.Int32
	failure  error
}

func (p *proxyFiles) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	if p.requests.Add(1) == 1 {
		return nil, p.failure
	}
	return p.FileLister.Filelist(r)
}

func (p *proxyFiles) Filecmd(*sftp.Request) error {
	p.requests.Add(1)
	return p.failure
}

func TestFileServiceProxyRejection(t *testing.T) {
	for _, first := range []string{"list", "mkdir", "upload", "download", "batch download"} {
		t.Run(first, func(t *testing.T) {
			handlers := sftp.InMemHandler()
			proxy := &proxyFiles{FileLister: handlers.FileList, failure: errors.New("target rejected sftp subsystem")}
			handlers.FileList, handlers.FileCmd = proxy, proxy
			s := uploadTestSession(t, handlers)
			s.fileService = FileService{State: "ready", Location: parseFileLocation([]byte(`{"permissions":{"upload":true,"download":true}}`))}
			d := &Desktop{current: s}
			const denied = "file-service-denied"
			switch first {
			case "mkdir":
				if err := d.Mkdir("/", "docs"); err == nil || err.Error() != denied {
					t.Errorf("mkdir rejection: %v", err)
				}
			case "upload":
				file := filepath.Join(t.TempDir(), "report.pdf")
				if err := os.WriteFile(file, []byte("test"), 0600); err != nil {
					t.Fatal(err)
				}
				batch := &transferBatch{paths: []string{file}, destination: "/", upload: true}
				result, err := s.runTransfer(t.Context(), batch, "", nil, func(Progress) {})
				if err != nil || result.Error != denied || result.Name != "report.pdf" || result.RetryID != "" || s.retry != nil {
					t.Errorf("upload rejection: %+v, %v", result, err)
				}
			case "download":
				if _, err := d.Download(t.Context(), []string{"/report.pdf"}, "zh-CN"); err == nil || err.Error() != denied {
					t.Errorf("download rejection: %v", err)
				}
			case "batch download":
				batch := &transferBatch{paths: []string{"/a", "/b"}, destination: t.TempDir()}
				result, err := s.runTransfer(t.Context(), batch, "", nil, func(Progress) {})
				if err != nil || result.Error != denied || result.RetryID != "" {
					t.Errorf("batch download rejection: %+v, %v", result, err)
				}
			}
			for range 3 {
				if _, err := d.List("/"); err == nil || err.Error() != denied {
					t.Errorf("list rejection: %v", err)
				}
			}
			if s.fileService.State != "denied" || proxy.requests.Load() != 1 {
				t.Errorf("service=%s, target requests=%d", s.fileService.State, proxy.requests.Load())
			}
		})
	}
}

func TestFileOperationFailureDoesNotDisableService(t *testing.T) {
	for _, failure := range []error{sftp.ErrSSHFxPermissionDenied, errors.New("target timed out"), errors.New("not target rejected sftp subsystem")} {
		handlers := sftp.InMemHandler()
		handlers.FileList = &proxyFiles{FileLister: handlers.FileList, failure: failure}
		d := &Desktop{current: uploadTestSession(t, handlers)}
		if _, err := d.List("/"); err == nil {
			t.Fatal("expected initial error")
		}
		if _, err := d.List("/"); err != nil {
			t.Errorf("list after %v: %v", failure, err)
		}
	}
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
		result, err := s.runTransfer(t.Context(), &transferBatch{paths: paths, destination: "/", upload: true}, "", nil, func(p Progress) {
			if id == "" {
				id = p.TransferID
			}
			if id == "" || id != p.TransferID {
				t.Fatal("expected a stable batch ID")
			}
			if p.Name == "second.bin" && (p.Done == p.Total) == atEnd {
				s.cancelTransfer(id)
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
		result, err = s.runTransfer(t.Context(), &transferBatch{paths: paths[1:2], destination: "/", upload: true}, "", nil, func(Progress) { s.cancelTransfer(id) })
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
	result, err := s.runTransfer(t.Context(), &transferBatch{paths: []string{p}, destination: "/", upload: true}, "", nil, func(p Progress) {
		if p.Done > 0 {
			s.cancelTransfer(p.TransferID)
		}
	})
	if err != nil || result.Error == "" || result.Canceled || result.Count != 0 {
		t.Fatalf("cleanup failure was not reported: %+v, %v", result, err)
	}
}

func TestUploadConflict(t *testing.T) {
	s := uploadTestSession(t, sftp.InMemHandler())
	name := filepath.Join(t.TempDir(), "report.txt")
	upload := func(content string, choice uploadChoice) error {
		t.Helper()
		if err := os.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return s.upload(t.Context(), name, "/", nil, func(filename string) (uploadChoice, error) {
			if content == "original" || filename != "report.txt" {
				t.Fatalf("unexpected conflict for %q", filename)
			}
			return choice, nil
		}, func(Progress) {})
	}
	if err := upload("original", skipUpload); err != nil {
		t.Fatal(err)
	}
	if err := upload("skipped", skipUpload); !errors.Is(err, errUploadSkipped) {
		t.Fatalf("skip: %v", err)
	}
	if err := upload("copy", keepBoth); err != nil {
		t.Fatal(err)
	}
	if err := upload("another", keepBoth); err != nil {
		t.Fatal(err)
	}
	check := func(remote, want string) {
		t.Helper()
		file, err := s.files.Open(remote)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		got, err := io.ReadAll(file)
		if err != nil || string(got) != want {
			t.Fatalf("%s: got %q, want %q, err %v", remote, got, want, err)
		}
	}
	check("/report.txt", "original")
	result, err := s.runTransfer(t.Context(), &transferBatch{paths: []string{name}, destination: "/", upload: true}, "", func(_ string, moreFiles bool) (uploadChoice, bool, error) {
		if moreFiles {
			t.Fatal("single file offered to apply the choice to more files")
		}
		return replaceFile, false, nil
	}, func(p Progress) {
		if p.Done == p.Total {
			s.cancelTransfer(p.TransferID)
		}
	})
	if err != nil || !result.Canceled || result.Count != 0 {
		t.Fatalf("canceled replacement: %+v, %v", result, err)
	}
	check("/report.txt", "original")
	if err := upload("new", replaceFile); err != nil {
		t.Fatal(err)
	}
	check("/report.txt", "new")
	check("/report (1).txt", "copy")
	check("/report (2).txt", "another")
	if files, err := s.files.ReadDir("/"); err != nil || len(files) != 3 {
		t.Fatalf("unexpected files: %v, %v", files, err)
	}
}

func TestBatchDownloadKeepsExistingFiles(t *testing.T) {
	s := uploadTestSession(t, sftp.InMemHandler())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".env", "report.txt"} {
		f, err := s.files.Create("/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(f, "remote "+name); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if err := s.download(t.Context(), "/"+name, filepath.Join(dir, name), true, func(Progress) {}); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{".env": "local", ".env (1)": "remote .env", "report.txt": "remote report.txt"} {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != want {
			t.Errorf("%s: got %q, want %q, err %v", name, data, want, err)
		}
	}
}
