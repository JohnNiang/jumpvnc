package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// One progress unit per file or empty directory. Keep the selected root
// separate from the relative path so native picker paths stay in Go.
type transferItem struct {
	source string
	rel    string // slash-separated, empty for a standalone file
	empty  bool
}

func (i transferItem) name() string {
	return path.Join(filepath.Base(i.source), i.rel)
}

var errUnsupportedEntry = errors.New("不支持传输符号链接或特殊文件")
var errSelectionChanged = errors.New("所选文件或文件夹已更改，请重新选择")
var errNotFolder = errors.New("目标位置已有同名文件或链接，无法创建文件夹")

// Scan before creating anything. Keep a completed plan for retries, including
// files the user skipped. An interrupted scan can simply start over.
func (b *transferBatch) plan(ctx context.Context, s *session, local *localFolder, result *TransferResult, preparing func(string)) error {
	if b.items != nil {
		result.Folder = b.folder
		return nil
	}
	if !b.upload && len(b.paths) > 1 {
		preparing("")
	}
	var items []transferItem
	for _, source := range b.paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		if b.upload {
			// Native drag sources may include a trailing slash. Strip it before
			// Lstat so it cannot turn a directory symlink into a directory.
			for part := range strings.SplitSeq(filepath.ToSlash(source), "/") {
				if part == ".." {
					return errors.New("本地文件路径无效")
				}
			}
			source = filepath.Clean(source)
		}
		item := transferItem{source: source}
		result.Name = item.name()
		if err := validEntryName(result.Name); err != nil {
			return err
		}
		var info os.FileInfo
		var err error
		if b.upload {
			if !filepath.IsAbs(source) {
				return errors.New("本地文件路径无效")
			}
			info, err = os.Lstat(source)
		} else {
			if _, err := remotePath(source); err != nil || source == "/" {
				return errors.New("远程路径无效")
			}
			if b.saveFile {
				items = append(items, item)
				continue
			}
			info, err = s.files.Lstat(source)
			// A denied subsystem applies to the whole batch, not just this path.
			if err != nil && proxyRejectedSFTP(err) {
				return err
			}
			// The selected parent directory must never become a file target if
			// the remote folder changes while the native dialog is open.
			if b.folder && len(b.paths) == 1 {
				if err != nil {
					return err
				}
				if !info.IsDir() {
					return errSelectionChanged
				}
			}
		}
		// Keep the existing per-file error and retry semantics for missing files.
		if err != nil || info.Mode().IsRegular() {
			items = append(items, item)
			continue
		}
		if !info.IsDir() {
			return errUnsupportedEntry
		}
		// A copied file may have been replaced by a directory since preview.
		if b.paste != nil {
			return errSelectionChanged
		}
		result.Folder = true
		preparing(result.Name)
		if err := ctx.Err(); err != nil {
			return err
		}
		if b.upload {
			if err := local.open(source); err != nil {
				return err
			}
		}
		if err := s.scanFolder(ctx, source, ".", local.root, &items, result); err != nil {
			return err
		}
	}
	b.items, b.folder = items, result.Folder
	return nil
}

func validEntryName(name string) error {
	if !utf8.ValidString(name) || !filepath.IsLocal(name) {
		return errors.New("文件名无效")
	}
	return fileName(name)
}

// Pin the download destination or current upload source for this attempt.
// Consecutive files share one handle, even for a large directory tree.
type localFolder struct {
	root *os.Root
}

func (u *localFolder) close() {
	if u.root != nil {
		u.root.Close()
		u.root = nil
	}
}

func (u *localFolder) open(name string) error {
	if u.root != nil && u.root.Name() == name {
		return nil
	}
	u.close()
	info, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errUnsupportedEntry
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		return err
	}
	if current, err := root.Stat("."); err != nil || !os.SameFile(info, current) {
		root.Close()
		return errSelectionChanged
	}
	u.root = root
	return nil
}

func (u *localFolder) stat(i transferItem) (os.FileInfo, error) {
	if i.rel == "" {
		return os.Lstat(i.source)
	}
	if err := u.open(i.source); err != nil {
		return nil, err
	}
	return u.root.Lstat(filepath.FromSlash(i.rel))
}

func (s *session) scanFolder(ctx context.Context, source, rel string, local *os.Root, items *[]transferItem, result *TransferResult) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var entries []fs.DirEntry
	if local != nil {
		list, err := fs.ReadDir(local.FS(), rel)
		if err != nil {
			return err
		}
		entries = list
	} else {
		dir, err := remotePath(path.Join(source, rel))
		if err != nil {
			return err
		}
		list, err := s.files.ReadDirContext(ctx, dir)
		if err != nil {
			return err
		}
		for _, info := range list {
			if !strings.HasPrefix(info.Name(), uploadPrefix) {
				entries = append(entries, fs.FileInfoToDirEntry(info))
			}
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	}
	if len(entries) == 0 {
		*items = append(*items, transferItem{source: source, rel: rel, empty: true})
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		result.Name = path.Join(filepath.Base(source), rel, e.Name())
		if err := validEntryName(e.Name()); err != nil {
			return err
		}
		child := path.Join(rel, e.Name())
		if local == nil {
			if _, err := remotePath(path.Join(source, child)); err != nil {
				return err
			}
		}
		switch {
		case e.IsDir():
			if err := s.scanFolder(ctx, source, child, local, items, result); err != nil {
				return err
			}
		case e.Type().IsRegular():
			*items = append(*items, transferItem{source: source, rel: child})
		default:
			return errUnsupportedEntry
		}
	}
	return nil
}

// Uploads merge into existing directories. Never use MkdirAll here: Stat
// would follow a symlink in an intermediate directory.
func (s *session) uploadDirectory(ctx context.Context, base, rel string, created map[string]bool) (string, error) {
	dir := base
	for part := range strings.SplitSeq(rel, "/") {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		dir = path.Join(dir, part)
		if created[dir] {
			continue
		}
		info, err := s.files.Lstat(dir)
		switch {
		case os.IsNotExist(err):
			if err := s.files.Mkdir(dir); err != nil {
				return "", err
			}
		case err != nil:
			return "", err
		case !info.IsDir():
			return "", errNotFolder
		}
		created[dir] = true
	}
	return dir, nil
}

// Reserve new directories exclusively, including on case-insensitive volumes.
// Keep the mapping across retries so an interrupted download stays in place.
func (b *transferBatch) downloadDirectory(ctx context.Context, root *os.Root, rel string) (string, error) {
	if b.localDirs == nil {
		b.localDirs = make(map[string]string)
	}
	var key, dir string
	for part := range strings.SplitSeq(rel, "/") {
		key = path.Join(key, part)
		if existing, ok := b.localDirs[key]; ok {
			info, err := root.Lstat(existing)
			if err != nil {
				return "", err
			}
			if !info.IsDir() {
				return "", errNotFolder
			}
			dir = existing
			continue
		}
		for n := 0; ; n++ {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			name := part
			if n > 0 {
				name = fmt.Sprintf("%s (%d)", part, n)
			}
			target := filepath.Join(dir, name)
			if err := root.Mkdir(target, 0700); err != nil {
				if os.IsExist(err) && n < 10000 {
					continue
				}
				return "", err
			}
			b.localDirs[key], dir = target, target
			break
		}
	}
	return dir, nil
}

func (i transferItem) directory() string {
	if i.empty {
		return i.name()
	}
	return path.Dir(i.name())
}

func (b *transferBatch) uploadItem(ctx context.Context, s *session, i transferItem, local *localFolder, created map[string]bool, resolve func(string) (uploadChoice, error), report func(Progress)) error {
	if err := local.open(i.source); err != nil {
		return err
	}
	dir, err := s.uploadDirectory(ctx, b.destination, i.directory(), created)
	if err != nil || i.empty {
		return err
	}
	if resolve != nil {
		choose := resolve
		resolve = func(string) (uploadChoice, error) { return choose(i.name()) }
	}
	return s.uploadFrom(ctx, local.root, filepath.FromSlash(i.rel), dir, nil, resolve, report)
}

func (b *transferBatch) downloadItem(ctx context.Context, s *session, i transferItem, root *os.Root, report func(Progress)) error {
	if i.rel == "" {
		return s.downloadTo(ctx, i.source, root, path.Base(i.source), true, report)
	}
	dir, err := b.downloadDirectory(ctx, root, i.directory())
	if err != nil || i.empty {
		return err
	}
	return s.downloadTo(ctx, path.Join(i.source, i.rel), root, filepath.Join(dir, path.Base(i.rel)), true, report)
}
