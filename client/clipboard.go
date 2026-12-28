package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
)

const clipboardTextLimit = 1024 * 1024

// The next read after editing a password may come from another tab or a
// reconnected session. Withhold that clipboard value until it changes.
type unlockClipboardGuard struct {
	pending bool
	blocked *[sha256.Size]byte
}

func (g *unlockClipboardGuard) withhold(data []byte) bool {
	if !g.pending && g.blocked == nil {
		return false
	}
	hash := sha256.Sum256(data)
	if g.pending {
		g.pending = false
		g.blocked = &hash
	}
	if *g.blocked == hash {
		return true
	}
	g.blocked = nil
	return false
}

func (v *Viewer) ProtectUnlockClipboard(ctx context.Context, id string) {
	if _, s := v.unlockSession(ctx, id); s != nil {
		mygo.RunOnMain(func() { v.clipboardGuard.pending = true })
	}
}

type ClipboardContent struct {
	Focused bool                `json:"focused"`
	HasText bool                `json:"hasText"`
	Text    string              `json:"text"`
	Files   *clipboardSelection `json:"files,omitempty"`
}

// Only the names and one-use ID cross the page bridge. Confirmation never
// re-reads a clipboard that may now belong to a different application.
type clipboardSelection struct {
	ID       string   `json:"id"`
	Names    []string `json:"names"`
	paths    []string
	original map[string]os.FileInfo
}

// Keep native clipboard access scoped to the current connection and foreground
// tab. A hidden desktop must never synchronize with the foreground desktop.
func (v *Viewer) clipboardCaller(ctx context.Context, id string) (*mygo.Window, error) {
	state, err := v.caller(ctx)
	if err != nil {
		return nil, err
	}
	if mygo.CallerPage(ctx) != v.front {
		return nil, nil
	}
	s, err := state.desktop.active()
	if err != nil {
		return nil, err
	}
	if s.id != id {
		return nil, errors.New("剪贴板连接已过期")
	}
	return mygo.CallerWindow(ctx), nil
}

func validClipboardText(text string) error {
	if len(text) > clipboardTextLimit {
		return errors.New("剪贴板文本超过 1 MiB")
	}
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return errors.New("剪贴板包含无效文本")
	}
	return nil
}

func (v *Viewer) ReadClipboard(ctx context.Context, id string) (ClipboardContent, error) {
	return v.readClipboard(ctx, id, false, true, false)
}

func (v *Viewer) PasteClipboard(ctx context.Context, id string, includeText, includeFiles bool) (ClipboardContent, error) {
	return v.readClipboard(ctx, id, true, includeText, includeFiles)
}

func (v *Viewer) readClipboard(ctx context.Context, id string, paste, includeText, includeFiles bool) (ClipboardContent, error) {
	var result ClipboardContent
	var paths []string
	var err error
	mygo.RunOnMain(func() {
		var win *mygo.Window
		win, err = v.clipboardCaller(ctx, id)
		if err != nil || win == nil || !win.IsFocused() {
			return
		}
		result.Focused = true
		// File managers may also advertise the selection as text. Polling
		// must neither fetch file URLs nor send their text aliases over RFB.
		if slices.Contains(mygo.Clipboard.Formats(), transfer.FileList) {
			if !paste {
				return
			}
			var data transfer.Data
			data, err = mygo.Clipboard.Read(transfer.FileList)
			if err == nil {
				paths, err = data.Files()
			}
			if err != nil || len(paths) != 0 {
				return
			}
			// GTK also uses URI lists for ordinary web links.
		}
		if !includeText {
			return
		}
		var data []byte
		data, err = mygo.Clipboard.ReadFormat(transfer.Text)
		if errors.Is(err, transfer.ErrFormat) {
			err = nil // Files/images are not an empty text clipboard.
			return
		}
		if err == nil && !v.clipboardGuard.withhold(data) {
			result.Text = string(data)
			err = validClipboardText(result.Text)
			result.HasText = err == nil
		}
	})
	if err != nil || !includeFiles || len(paths) == 0 {
		return result, err
	}
	s, err := v.pasteSession(ctx, id)
	if err != nil {
		return result, err
	}
	result.Files, err = s.previewPaste(ctx, paths)
	return result, err
}

func (v *Viewer) pasteSession(ctx context.Context, id string) (*session, error) {
	page, err := v.caller(ctx)
	if err != nil {
		return nil, err
	}
	s, err := page.desktop.sessionByID(id)
	if err != nil {
		return nil, err
	}
	// Opening SFTP holds filesMu. Never stall desktop input behind it.
	if !s.filesMu.TryLock() {
		return nil, errors.New("文件服务正在连接，请稍后再粘贴")
	}
	defer s.filesMu.Unlock()
	if err := s.fileAccessError(); err != nil {
		return nil, err
	}
	p := s.fileLocation().Permissions
	if p != nil && !p.Upload {
		return nil, errors.New("无权上传文件")
	}
	managed := page.launch != nil || page.server.FromJumpServer || page.server.FromJumpServerFile
	if p != nil && p.Paste != nil {
		if !*p.Paste {
			return nil, errors.New("当前连接不允许粘贴文件")
		}
	} else if managed {
		return nil, errors.New("未获得粘贴授权，请使用文件传输上传")
	}
	return s, nil
}

func (s *session) previewPaste(ctx context.Context, paths []string) (*clipboardSelection, error) {
	selection := &clipboardSelection{ID: rand.Text(), paths: paths, original: make(map[string]os.FileInfo, len(paths))}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.HasPrefix(filepath.ToSlash(path), "//") {
			return nil, errors.New("本地文件路径无效")
		}
		name := filepath.Base(path)
		if err := validEntryName(name); err != nil {
			return nil, err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return nil, errors.New("无法读取本机文件，请重新复制")
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("只能粘贴普通文件，文件夹请使用「上传文件夹」")
		}
		if runtime.GOOS == "windows" {
			// Windows Lstat can defer reading the file ID until SameFile.
			// Capture it from a handle before the user confirms the selection.
			file, err := os.Open(path)
			if err != nil {
				return nil, errors.New("无法读取本机文件，请重新复制")
			}
			snapshot, err := file.Stat()
			file.Close()
			if err != nil || !snapshot.Mode().IsRegular() || !os.SameFile(info, snapshot) {
				return nil, errSelectionChanged
			}
			info = snapshot
		}
		selection.Names = append(selection.Names, name)
		selection.original[path] = info
	}
	s.paste.Store(selection)
	return selection, nil
}

func (s *session) takePaste(token string) *clipboardSelection {
	selection := s.paste.Load()
	if selection == nil || selection.ID != token || !s.paste.CompareAndSwap(selection, nil) {
		return nil
	}
	return selection
}

func (v *Viewer) CancelClipboardFiles(ctx context.Context, id, token string) {
	if s, err := v.callerSession(ctx, id); err == nil {
		s.takePaste(token)
	}
}

func (v *Viewer) UploadClipboard(ctx context.Context, id, token, directory, locale string) (TransferResult, error) {
	s, err := v.pasteSession(ctx, id)
	if err != nil {
		return TransferResult{}, err
	}
	var selection *clipboardSelection
	mygo.RunOnMain(func() {
		if win, err := v.clipboardCaller(ctx, id); err == nil && win != nil && win.IsFocused() {
			selection = s.takePaste(token)
		}
	})
	if selection == nil {
		return TransferResult{}, errors.New("粘贴已失效，请重新复制文件")
	}
	batch := &transferBatch{paths: selection.paths, destination: directory, upload: true, paste: selection}
	return transferFiles(ctx, s, batch, "", locale)
}

func (v *Viewer) WriteClipboard(ctx context.Context, id, text string) (bool, error) {
	return v.PrepareClipboardText(ctx, id, text, true)
}

// Manual sends still require a valid, focused session when local sync is off.
func (v *Viewer) PrepareClipboardText(ctx context.Context, id, text string, copyToLocal bool) (bool, error) {
	if err := validClipboardText(text); err != nil {
		return false, err
	}
	var ready bool
	var err error
	mygo.RunOnMain(func() {
		var win *mygo.Window
		win, err = v.clipboardCaller(ctx, id)
		if err != nil || win == nil || !win.IsFocused() {
			return
		}
		if copyToLocal {
			err = mygo.Clipboard.Write(transfer.TextData(text))
		}
		ready = err == nil
	})
	return ready, err
}

// CopyDiagnostics only writes to the local clipboard, including after the
// remote session has closed. It never needs a live desktop or a clipboard read.
func (v *Viewer) CopyDiagnostics(ctx context.Context, text string) error {
	if _, err := v.caller(ctx); err != nil {
		return err
	}
	if len(text) == 0 || len(text) > 1024 || !utf8.ValidString(text) {
		return errors.New("invalid diagnostic text")
	}
	var err error
	mygo.RunOnMain(func() {
		v.mu.RLock()
		defer v.mu.RUnlock()
		win := mygo.CallerWindow(ctx)
		if v.front != mygo.CallerPage(ctx) || v.sessions[v.front] == nil || win == nil || !win.IsFocused() {
			err = errors.New("inactive viewer")
			return
		}
		err = mygo.Clipboard.Write(transfer.TextData(text))
	})
	return err
}
