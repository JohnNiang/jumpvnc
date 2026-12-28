package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/pkg/sftp"
)

func TestPasteSessionAccess(t *testing.T) {
	s := uploadTestSession(t, sftp.InMemHandler())
	s.id = "current"
	page := &viewerSession{desktop: &Desktop{current: s}}
	v := &Viewer{sessions: map[*mygo.Page]*viewerSession{nil: page}}
	if _, err := v.pasteSession(t.Context(), "stale"); err == nil {
		t.Fatal("accepted expired session")
	}
	s.filesMu.Lock()
	_, err := v.pasteSession(t.Context(), s.id)
	s.filesMu.Unlock()
	if err == nil {
		t.Fatal("accepted while SFTP is still opening")
	}
	for _, tc := range []struct {
		managed  bool
		location string
		allowed  bool
	}{
		{false, "{}", true},
		{false, `{"permissions":{"upload":false}}`, false},
		{true, "{}", false},
		{true, `{"permissions":{"upload":true}}`, false},
		{true, `{"permissions":{"upload":true,"paste":"yes"}}`, false},
		{true, `{"permissions":{"upload":false,"paste":true}}`, false},
		{true, `{"permissions":{"upload":true,"paste":false}}`, false},
		{true, `{"permissions":{"upload":true,"paste":true},"maxPasteBytes":-1}`, false},
		{true, `{"permissions":{"upload":true,"list":false,"paste":true}}`, true},
	} {
		s.fileService.Location = parseFileLocation([]byte(tc.location))
		page.server.FromJumpServer = tc.managed
		if _, err := v.pasteSession(t.Context(), s.id); (err == nil) != tc.allowed {
			t.Errorf("managed=%v, %s: %v", tc.managed, tc.location, err)
		}
	}
	s.fileService.State = "denied"
	if _, err := v.pasteSession(t.Context(), s.id); err != errFileServiceDenied {
		t.Errorf("paste after rejection: %v", err)
	}
}

func TestPasteSelectionIsPrivateAndSingleUse(t *testing.T) {
	s := &session{}
	dir := t.TempDir()
	file := filepath.Join(dir, "报告.txt")
	if err := os.WriteFile(file, []byte("demo"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{dir, "relative.txt", filepath.Join(dir, "missing"), "//host/share/file"} {
		if _, err := s.previewPaste(t.Context(), []string{file, bad}); err == nil || s.paste.Load() != nil {
			t.Fatalf("accepted mixed selection with %q", bad)
		}
	}
	first, err := s.previewPaste(t.Context(), []string{file})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(first)
	if err != nil || strings.Contains(string(raw), filepath.Base(dir)) || !strings.Contains(string(raw), "报告.txt") {
		t.Fatalf("unexpected preview: %s, %v", raw, err)
	}
	second, err := s.previewPaste(t.Context(), []string{file})
	if err != nil || s.takePaste(first.ID) != nil || s.takePaste(second.ID) != second || s.takePaste(second.ID) != nil {
		t.Fatalf("stale or repeated selection accepted: %v", err)
	}
}

func TestPasteLimitsAndReplacedFile(t *testing.T) {
	s := uploadTestSession(t, sftp.InMemHandler())
	dir := t.TempDir()
	file := filepath.Join(dir, "paste.txt")
	if err := os.WriteFile(file, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	selection, err := s.previewPaste(t.Context(), []string{file})
	if err != nil {
		t.Fatal(err)
	}
	run := func(paste *clipboardSelection) TransferResult {
		t.Helper()
		batch := &transferBatch{paths: selection.paths, destination: "/", upload: true, paste: paste}
		result, err := s.runTransfer(t.Context(), batch, "", nil, func(Progress) {})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	s.fileService.Location = parseFileLocation([]byte(`{"root":"/","maxUploadBytes":8,"maxPasteBytes":3}`))
	if result := run(selection); result.MaxUploadBytes != 3 || result.Count != 0 {
		t.Fatalf("paste limit: %+v", result)
	}
	s.fileService.Location.MaxUploadBytes = 2
	if result := run(selection); result.MaxUploadBytes != 2 || result.Count != 0 {
		t.Fatalf("upload limit: %+v", result)
	}
	s.fileService.Location.MaxUploadBytes = 8
	if result := run(nil); result.Count != 1 {
		t.Fatalf("regular upload inherited clipboard limit: %+v", result)
	}
	if err := os.Rename(file, file+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if result := run(selection); result.Error != errSelectionChanged.Error() || result.RetryID != "" {
		t.Fatalf("replaced file: %+v", result)
	}
	if err := os.Rename(file, file+".new"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file, 0700); err != nil {
		t.Fatal(err)
	}
	if result := run(selection); result.Error != errSelectionChanged.Error() || result.Folder {
		t.Fatalf("folder traversal: %+v", result)
	}
}

func TestPasteRetryKeepsConfirmedSelection(t *testing.T) {
	s := uploadTestSession(t, sftp.InMemHandler())
	s.fileService.Location = &FileLocation{MaxPasteBytes: 4}
	file := filepath.Join(t.TempDir(), "data.txt")
	if err := os.WriteFile(file, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	selection, err := s.previewPaste(t.Context(), []string{file})
	if err != nil {
		t.Fatal(err)
	}
	batch := &transferBatch{paths: selection.paths, destination: "/", upload: true, paste: s.takePaste(selection.ID)}
	first, err := s.runTransfer(t.Context(), batch, "", nil, func(p Progress) { s.cancelTransfer(p.TransferID) })
	if err != nil || !first.Canceled || first.RetryID == "" {
		t.Fatalf("cancel: %+v, %v", first, err)
	}
	if _, err := s.files.Stat("/data.txt"); !os.IsNotExist(err) {
		t.Fatalf("unexpected remote file after cancel: %v", err)
	}
	retry, err := s.runTransfer(t.Context(), nil, first.RetryID, nil, func(Progress) {})
	if err != nil || retry.Count != 1 || retry.Error != "" {
		t.Fatalf("retry at exact paste limit: %+v, %v", retry, err)
	}
	if info, err := s.files.Stat("/data.txt"); err != nil || info.Size() != 4 {
		t.Fatalf("unexpected file after retry: %v, %v", info, err)
	}
}

func TestClipboardTextValidation(t *testing.T) {
	for _, text := range []string{"", "中文\n😀", strings.Repeat("x", clipboardTextLimit)} {
		if err := validClipboardText(text); err != nil {
			t.Fatal(err)
		}
	}
	for _, text := range []string{"a\x00b", string([]byte{0xff}), strings.Repeat("x", clipboardTextLimit+1)} {
		if err := validClipboardText(text); err == nil {
			t.Fatal("accepted invalid clipboard text")
		}
	}
}

func TestUnlockClipboardAcrossTabs(t *testing.T) {
	var g unlockClipboardGuard
	if g.withhold([]byte("ordinary")) {
		t.Fatal("blocked ordinary clipboard")
	}
	g.pending = true
	for range 3 {
		if !g.withhold([]byte("sensitive")) {
			t.Fatal("released an unchanged clipboard")
		}
	}
	g.pending = true
	if !g.withhold([]byte("another draft")) || g.withhold([]byte("new copy")) {
		t.Fatal("unexpected clipboard after second edit")
	}
}
