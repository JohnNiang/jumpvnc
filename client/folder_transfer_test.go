package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/pkg/sftp"
)

func TestMixedFolderRoundTrip(t *testing.T) {
	s := uploadTestSession(t, sftp.InMemHandler())
	src, dst := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "项目", "子目录", "空目录"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"项目/子目录/说明.txt", "附件.bin"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Merge into an existing folder, keeping both copies of its conflicting file.
	if err := s.files.MkdirAll("/目标/项目/子目录"); err != nil {
		t.Fatal(err)
	}
	seedTransferFile(t, s, "/目标/项目/子目录/说明.txt")
	s.fileService.Location = parseFileLocation([]byte(`{"permissions":{"upload":true,"download":false,"list":false}}`))
	upload := &transferBatch{
		upload: true, destination: "/目标",
		paths: []string{filepath.Join(src, "项目"), filepath.Join(src, "附件.bin")},
	}
	result, err := s.runTransfer(t.Context(), upload, "", func(string, bool) (uploadChoice, bool, error) {
		return keepBoth, false, nil
	}, func(Progress) {})
	if err != nil || result.Error != "" || result.Count != 3 || result.FileCount != 3 {
		t.Fatalf("upload: %+v, %v", result, err)
	}

	s.fileService.Location = nil
	download := &transferBatch{paths: []string{"/目标/项目", "/目标/附件.bin"}, destination: dst}
	result, err = s.runTransfer(t.Context(), download, "", nil, func(Progress) {})
	if err != nil || result.Error != "" || result.Count != 4 || result.FileCount != 4 {
		t.Fatalf("download: %+v, %v", result, err)
	}
	for name, want := range map[string]string{
		"项目/子目录/说明.txt":     "/目标/项目/子目录/说明.txt",
		"项目/子目录/说明 (1).txt": "项目/子目录/说明.txt",
		"附件.bin":            "附件.bin",
	} {
		if data, err := os.ReadFile(filepath.Join(dst, name)); err != nil || string(data) != want {
			t.Errorf("%s: got %q, want %q, err %v", name, data, want, err)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(dst, "项目", "子目录", "空目录")); err != nil || len(entries) != 0 {
		t.Errorf("empty folder: %v, %v", entries, err)
	}
}

func TestFolderDownloadRetryKeepsNumberedRoot(t *testing.T) {
	s := uploadTestSession(t, sftp.InMemHandler())
	if err := s.files.Mkdir("/日志"); err != nil {
		t.Fatal(err)
	}
	seedTransferFile(t, s, "/日志/a")
	seedTransferFile(t, s, "/日志/b")
	dst := t.TempDir()
	if err := os.Mkdir(filepath.Join(dst, "日志"), 0700); err != nil {
		t.Fatal(err)
	}
	batch := &transferBatch{paths: []string{"/日志"}, destination: dst}
	result, err := s.runTransfer(t.Context(), batch, "", nil, func(p Progress) {
		if p.Count == 1 && p.Total > 0 && p.Done == 0 {
			s.cancelTransfer(p.TransferID)
		}
	})
	if err != nil || !result.Canceled || result.Count != 1 || result.RetryID == "" || result.Name != "日志/b" {
		t.Fatalf("cancel: %+v, %v", result, err)
	}
	root := filepath.Join(dst, "日志 (1)")
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 || entries[0].Name() != "a" {
		t.Fatalf("partial folder: %v, %v", entries, err)
	}
	retry, err := s.runTransfer(t.Context(), nil, result.RetryID, nil, func(Progress) {})
	if err != nil || retry.Error != "" || retry.Count != 2 || retry.FileCount != 2 || retry.RetryID != "" {
		t.Fatalf("retry: %+v, %v", retry, err)
	}
	for _, dir := range []string{dst, root} {
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
			t.Fatalf("unexpected copies in %q: %v, %v", dir, entries, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, "b")); err != nil || string(data) != "/日志/b" {
		t.Fatalf("retried file: %q, %v", data, err)
	}
}

func TestFolderLimitCheckedBeforeCreatingDirectories(t *testing.T) {
	s := uploadTestSession(t, sftp.InMemHandler())
	s.fileService.Location = &FileLocation{MaxUploadBytes: 4}
	dir := filepath.Join(t.TempDir(), "包")
	if err := os.MkdirAll(filepath.Join(dir, "a"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b"), []byte("large"), 0600); err != nil {
		t.Fatal(err)
	}
	batch := &transferBatch{paths: []string{dir}, destination: "/", upload: true}
	result, err := s.runTransfer(t.Context(), batch, "", nil, func(Progress) {})
	if err != nil || result.Error == "" || result.Name != "包/b" || result.MaxUploadBytes != 4 || result.Count != 0 || result.RetryID != "" {
		t.Fatalf("preflight: %+v, %v", result, err)
	}
	if entries, err := s.files.ReadDir("/"); err != nil || len(entries) != 0 {
		t.Fatalf("remote changes before rejection: %v, %v", entries, err)
	}
}

func TestFolderTransfersRejectLinks(t *testing.T) {
	t.Run("upload", func(t *testing.T) {
		s := uploadTestSession(t, sftp.InMemHandler())
		dir := filepath.Join(t.TempDir(), "src")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), filepath.Join(dir, "link")); err != nil {
			t.Skipf("cannot create local symlink: %v", err)
		}
		batch := &transferBatch{paths: []string{dir}, destination: "/", upload: true}
		result, err := s.runTransfer(t.Context(), batch, "", nil, func(Progress) {})
		if err != nil || result.Error == "" || result.Name != "src/link" || result.Count != 0 {
			t.Fatalf("local link: %+v, %v", result, err)
		}
		if _, err := s.files.Lstat("/src/link"); !os.IsNotExist(err) {
			t.Fatalf("link should not be copied: %v", err)
		}
	})
	t.Run("download", func(t *testing.T) {
		s := uploadTestSession(t, sftp.InMemHandler())
		if err := s.files.Mkdir("/src"); err != nil {
			t.Fatal(err)
		}
		seedTransferFile(t, s, "/outside")
		if err := s.files.Symlink("/outside", "/src/link"); err != nil {
			t.Fatal(err)
		}
		batch := &transferBatch{paths: []string{"/src"}, destination: t.TempDir()}
		result, err := s.runTransfer(t.Context(), batch, "", nil, func(Progress) {})
		if err != nil || result.Error == "" || result.Name != "src/link" || result.Count != 0 {
			t.Fatalf("remote link: %+v, %v", result, err)
		}
		if _, err := os.Lstat(filepath.Join(batch.destination, "src", "link")); !os.IsNotExist(err) {
			t.Fatalf("link should not be copied: %v", err)
		}
	})
}

func TestFolderSelectionChangedBeforeDownload(t *testing.T) {
	s := uploadTestSession(t, sftp.InMemHandler())
	// The directory picker already returned a parent. A vanished remote
	// directory must not turn that parent into the name of a downloaded file.
	dst := filepath.Join(t.TempDir(), "下载")
	if err := os.Mkdir(dst, 0700); err != nil {
		t.Fatal(err)
	}
	batch := &transferBatch{paths: []string{"/日志"}, destination: dst, folder: true}
	result, err := s.runTransfer(t.Context(), batch, "", nil, func(Progress) {})
	if err != nil || result.RetryID == "" || result.Count != 0 {
		t.Fatalf("missing directory: %+v, %v", result, err)
	}
	seedTransferFile(t, s, "/日志")
	retry, err := s.runTransfer(t.Context(), nil, result.RetryID, nil, func(Progress) {})
	if err != nil || retry.Error != errSelectionChanged.Error() || retry.Name != "日志" || retry.Count != 0 {
		t.Fatalf("replaced directory: %+v, %v", retry, err)
	}
	if entries, err := os.ReadDir(filepath.Dir(dst)); err != nil || len(entries) != 1 || !entries[0].IsDir() {
		t.Fatalf("download escaped the chosen folder: %v, %v", entries, err)
	}
}

func TestFolderUploadCancelScanAndRetry(t *testing.T) {
	s := uploadTestSession(t, sftp.InMemHandler())
	dir := filepath.Join(t.TempDir(), "空目录")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	batch := &transferBatch{upload: true, paths: []string{dir + string(filepath.Separator)}, destination: "/"}
	result, err := s.runTransfer(t.Context(), batch, "", nil, func(p Progress) {
		if p.FileCount == 0 {
			s.cancelTransfer(p.TransferID)
		}
	})
	if err != nil || !result.Canceled || result.Count != 0 || result.RetryID == "" {
		t.Fatalf("cancel scan: %+v, %v", result, err)
	}
	if _, err := s.files.Lstat("/空目录"); !os.IsNotExist(err) {
		t.Fatalf("created before scan completed: %v", err)
	}
	retry, err := s.runTransfer(t.Context(), nil, result.RetryID, nil, func(Progress) {})
	if err != nil || retry.Error != "" || retry.Count != 1 || !retry.Folder {
		t.Fatalf("retry: %+v, %v", retry, err)
	}
	if info, err := s.files.Lstat("/空目录"); err != nil || !info.IsDir() {
		t.Fatalf("empty directory missing: %v", err)
	}
}

func TestFolderUploadRejectsDroppedLinkWithSeparator(t *testing.T) {
	s := uploadTestSession(t, sftp.InMemHandler())
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	batch := &transferBatch{upload: true, paths: []string{link + string(filepath.Separator)}, destination: "/"}
	result, err := s.runTransfer(t.Context(), batch, "", nil, func(Progress) {})
	if err != nil || result.Error != errUnsupportedEntry.Error() || result.Count != 0 {
		t.Fatalf("dropped link: %+v, %v", result, err)
	}
}
