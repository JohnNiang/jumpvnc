package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const uploadPrefix = ".jumpvnc-upload-"

type FileLocation struct {
	Root        string           `json:"root"`
	Home        bool             `json:"home"`
	Permissions *FilePermissions `json:"permissions,omitempty"`
}

type FilePermissions struct {
	Upload   bool `json:"upload"`
	Download bool `json:"download"`
}

func readFileLocation(client *ssh.Client) *FileLocation {
	ok, data, err := client.SendRequest("sftp-location@jumpvnc", true, nil)
	if err == nil && !ok {
		// Older servers retain the previous extension name.
		ok, data, err = client.SendRequest("sftp-location@sshvnc", true, nil)
	}
	if err != nil || !ok || len(data) > 16384 {
		return nil
	}
	return parseFileLocation(data)
}

func parseFileLocation(data []byte) *FileLocation {
	var location FileLocation
	if json.Unmarshal(data, &location) != nil {
		return nil
	}
	// A JumpServer session can publish permissions without exposing the asset path.
	if location.Root == "" || len(location.Root) > 4096 || strings.ContainsAny(location.Root, "\x00\r\n") {
		if location.Permissions != nil {
			return &FileLocation{Permissions: location.Permissions}
		}
		return nil
	}
	return &location
}

type FileEntry struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
	Dir      bool   `json:"dir"`
	Regular  bool   `json:"regular"`
}

func remotePath(name string) (string, error) {
	if len(name) > 4096 || !strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\:\x00") || path.Clean(name) != name {
		return "", errors.New("远程路径无效")
	}
	return name, nil
}

func fileName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\:\x00") ||
		strings.HasSuffix(name, " ") || strings.HasSuffix(name, ".") || strings.HasPrefix(name, uploadPrefix) {
		return errors.New("文件名无效")
	}
	return nil
}

func (s *session) list(directory string) ([]FileEntry, error) {
	directory, err := remotePath(directory)
	if err != nil {
		return nil, err
	}
	entries, err := s.files.ReadDir(directory)
	if errors.Is(err, os.ErrPermission) {
		return nil, errors.New("无权访问此目录")
	}
	if err != nil {
		return nil, err
	}
	result := make([]FileEntry, 0, len(entries))
	for _, info := range entries {
		if strings.HasPrefix(info.Name(), uploadPrefix) {
			continue
		}
		result = append(result, FileEntry{
			Name: info.Name(), Size: info.Size(), Modified: info.ModTime().Unix(),
			Dir: info.IsDir(), Regular: info.Mode().IsRegular(),
		})
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].Dir != result[j].Dir {
			return result[i].Dir
		}
		return strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name)
	})
	return result, nil
}

type UploadResult struct {
	Skipped  int  `json:"skipped"`
	Count    int  `json:"count"`
	Canceled bool `json:"canceled"`
}

type uploadBatch struct {
	id     string
	cancel context.CancelFunc
}

func (s *session) cancelUpload(id string) {
	if batch := s.uploading.Load(); batch != nil && batch.id == id {
		batch.cancel()
	}
}

type uploadChoice int

const (
	skipUpload uploadChoice = iota
	keepBoth
	replaceFile
)

// Match KoKo's "report (1).txt" convention without treating ".env" as an extension.
func numberedName(name string, index int) string {
	ext := path.Ext(name)
	if ext == name {
		ext = ""
	}
	return fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), index, ext)
}

var errUploadSkipped = errors.New("upload skipped")

func (s *session) uploadFiles(ctx context.Context, files []string, directory string, resolve func(string) (uploadChoice, error), report func(Progress)) (UploadResult, error) {
	var result UploadResult
	if _, err := remotePath(directory); err != nil {
		return result, err
	}
	if !s.busy.CompareAndSwap(false, true) {
		return result, errors.New("另一个传输正在进行")
	}
	defer s.busy.Store(false)

	// Keep the request alive until the temporary file has been closed and removed.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	batch := &uploadBatch{id: rand.Text(), cancel: cancel}
	s.uploading.Store(batch)
	defer s.uploading.Store(nil)

	for _, file := range files {
		err := s.upload(ctx, file, directory, resolve, func(p Progress) {
			p.UploadID = batch.id
			report(p)
		})
		if errors.Is(err, errUploadSkipped) {
			result.Skipped++
			continue
		}
		if errors.Is(err, context.Canceled) {
			result.Canceled = true
			return result, nil
		}
		if err != nil {
			return result, fmt.Errorf("已上传 %d 项，%s: %w", result.Count, filepath.Base(file), err)
		}
		result.Count++
	}
	return result, nil
}

func (s *session) upload(ctx context.Context, local, directory string, resolve func(string) (uploadChoice, error), report func(Progress)) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	name := filepath.Base(local)
	if err := fileName(name); err != nil {
		return err
	}
	if !filepath.IsAbs(local) {
		return errors.New("本地文件路径无效")
	}
	candidate, err := os.Lstat(local)
	if err != nil {
		return err
	}
	if !candidate.Mode().IsRegular() {
		return errors.New("请选择普通文件")
	}
	input, err := os.Open(local)
	if err != nil {
		return err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("请选择普通文件，目录上传暂不支持")
	}
	target := path.Join(directory, name)
	var choice uploadChoice
	if existing, err := s.files.Lstat(target); err == nil {
		if !existing.Mode().IsRegular() {
			return errors.New("远程目录已有同名文件夹或特殊文件")
		}
		if resolve == nil {
			return errors.New("远程目录已有同名文件")
		}
		choice, err = resolve(name)
		if err != nil {
			return err
		}
		if choice != replaceFile && choice != keepBoth {
			return errUploadSkipped
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	temp := path.Join(directory, uploadPrefix+rand.Text())
	output, err := s.files.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	defer func() {
		if err == nil {
			return
		}
		cleanupErr := s.files.Remove(temp)
		if cleanupErr != nil && !os.IsNotExist(cleanupErr) && errors.Is(err, context.Canceled) {
			err = fmt.Errorf("清理未完成的上传文件失败: %w", cleanupErr)
		}
	}()
	err = copyFile(ctx, output, input, Progress{Name: name, Total: info.Size()}, report)
	if closeErr := output.Close(); closeErr != nil {
		return errors.Join(err, closeErr)
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	switch choice {
	case replaceFile:
		// Never remove the original if the server lacks posix-rename.
		return s.files.PosixRename(temp, target)
	case keepBoth:
		return s.commitUploadCopy(ctx, temp, directory, name)
	default:
		return s.files.Rename(temp, target)
	}
}

func (s *session) commitUploadCopy(ctx context.Context, temp, directory, name string) error {
	for i := 1; i <= 10000; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		target := path.Join(directory, numberedName(name, i))
		if _, err := s.files.Lstat(target); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.files.Rename(temp, target); err != nil {
			// SFTP v3 can report a generic failure when a concurrent upload won.
			if _, statErr := s.files.Lstat(target); statErr == nil {
				continue
			}
			return err
		}
		return nil
	}
	return os.ErrExist
}

func (s *session) download(remote, local string, batch bool, report func(Progress)) error {
	input, err := s.files.Open(remote)
	if err != nil {
		return err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("请选择普通文件")
	}
	var output *os.File
	if batch {
		// The folder picker doesn't confirm individual replacements. Reserve a
		// new file exclusively, including on case-insensitive file systems.
		name := filepath.Base(local)
		for i := 0; i <= 10000; i++ {
			if i > 0 {
				local = filepath.Join(filepath.Dir(local), numberedName(name, i))
			}
			output, err = os.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if !os.IsExist(err) {
				break
			}
		}
	} else {
		output, err = os.CreateTemp(filepath.Dir(local), ".jumpvnc-download-*")
	}
	if err != nil {
		return err
	}
	err = copyFile(s.ctx, output, input, Progress{Name: path.Base(remote), Total: info.Size()}, report)
	if err := errors.Join(err, output.Close()); err != nil {
		os.Remove(output.Name())
		return err
	}
	if batch {
		return nil
	}
	defer os.Remove(output.Name())
	return os.Rename(output.Name(), local)
}

type Progress struct {
	UploadID string `json:"uploadID,omitempty"`
	Name     string `json:"name"`
	Done     int64  `json:"done"`
	Total    int64  `json:"total"`
}

type progressWriter struct {
	ctx context.Context
	io.Writer
	Progress
	report func(Progress)
	last   time.Time
}

func (w *progressWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := w.Writer.Write(p)
	w.Done += int64(n)
	if time.Since(w.last) >= 100*time.Millisecond {
		w.report(w.Progress)
		w.last = time.Now()
	}
	return n, err
}

func copyFile(ctx context.Context, dst io.Writer, src io.Reader, progress Progress, report func(Progress)) error {
	report(progress)
	w := &progressWriter{ctx: ctx, Writer: dst, Progress: progress, report: report, last: time.Now()}
	_, err := io.Copy(w, src)
	if err == nil && w.Done != progress.Total {
		err = fmt.Errorf("传输期间文件大小改变了（已传输 %d / %d 字节）", w.Done, progress.Total)
	}
	report(w.Progress)
	return err
}
