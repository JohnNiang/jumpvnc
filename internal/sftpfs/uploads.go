package sftpfs

import (
	"os"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	uploadPrefix = ".jumpvnc-upload-"
	uploadGrace  = 5 * time.Minute
)

// Only the exact Viewer staging format (crypto/rand.Text) is eligible.
var uploadName = regexp.MustCompile("^" + regexp.QuoteMeta(uploadPrefix) + "[A-Z2-7]{26}$")

type upload struct {
	owner *handler
	name  string
	info  os.FileInfo
}

func uploadKey(name string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(name)
	}
	return name
}

// All changes to both indexes are serialized with SFTP open, remove and rename.
func (h *handler) trackUpload(name string) *upload {
	if h.uploads == nil {
		h.uploads = make(map[*upload]struct{})
	}
	u := &upload{owner: h, name: name}
	h.uploads[u] = struct{}{}
	h.fs.uploads[uploadKey(name)] = u
	return u
}

func (fs *Filesystem) forgetUpload(name string) {
	key := uploadKey(name)
	if u := fs.uploads[key]; u != nil {
		delete(fs.uploads, key)
		delete(u.owner.uploads, u)
		if len(u.owner.uploads) == 0 && u.owner.timer != nil {
			u.owner.timer.Stop()
		}
	}
}

func (f *file) closeUpload() error {
	fs := f.h.fs
	fs.mutations.Lock()
	defer fs.mutations.Unlock()
	u := f.upload
	info, statErr := f.fd.Stat()
	err := f.fd.Close()
	if fs.uploads[uploadKey(u.name)] != u {
		return err
	}
	// Windows can finalize the modification time only after the last close.
	current, lookupErr := fs.root.Lstat(u.name)
	if err != nil || statErr != nil || lookupErr != nil || !current.Mode().IsRegular() || !os.SameFile(info, current) {
		fs.forgetUpload(u.name)
	} else {
		u.info = current
	}
	return err
}

func (h *handler) endSession() {
	h.fs.mutations.Lock()
	defer h.fs.mutations.Unlock()
	if len(h.uploads) != 0 {
		h.timer = time.AfterFunc(uploadGrace, h.cleanupUploads)
	}
}

func (h *handler) cleanupUploads() {
	fs := h.fs
	fs.mutations.Lock()
	defer fs.mutations.Unlock()
	for u := range h.uploads {
		fs.forgetUpload(u.name)
		info, err := fs.root.Lstat(u.name)
		if err != nil || u.info == nil || !info.Mode().IsRegular() || !os.SameFile(info, u.info) ||
			info.Size() != u.info.Size() || !info.ModTime().Equal(u.info.ModTime()) {
			continue
		}
		h.result("CleanupUpload", u.name, "", fs.root.Remove(u.name))
	}
}
