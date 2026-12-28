package main

import (
	"errors"
	"time"

	"github.com/jumpserver/jumpvnc/internal/updates"
)

// Only the interactive tray owns these preferences, never the system service.
type serverUpdatePrefs struct {
	Disabled bool             `json:"disabled"`
	Checked  time.Time        `json:"checked"`
	Seen     string           `json:"seen,omitempty"`
	Release  *updates.Release `json:"release,omitempty"`
}

type serverUpdates struct {
	serverUpdatePrefs
	version string
	busy    bool
	manual  bool
	status  string
	failed  bool
}

func newServerUpdates(version string, prefs serverUpdatePrefs) serverUpdates {
	u := serverUpdates{version: version, serverUpdatePrefs: prefs}
	// A stored URL is never trusted, especially when the tray runs elevated.
	if !u.automatic() || !u.available() || !u.Release.Valid(updates.Server) {
		u.Release = nil
	} else {
		u.Release.Notes = serverReleaseSummary(u.Release.Notes)
	}
	return u
}

func (u *serverUpdates) automatic() bool {
	return !u.Disabled && updates.IsStable(u.version)
}

func (u *serverUpdates) available() bool {
	return u.Release != nil && updates.Newer(u.Release.Version, u.version)
}

func (u *serverUpdates) unread() bool {
	return u.automatic() && u.available() && u.Seen != u.Release.Version
}

func (u *serverUpdates) delay(now time.Time) time.Duration {
	if !u.automatic() || u.busy {
		return 0
	}
	if u.Checked.After(now) {
		return 10 * time.Second
	}
	return max(10*time.Second, u.Checked.Add(24*time.Hour).Sub(now))
}

func (u *serverUpdates) begin(now time.Time, manual bool) bool {
	age := now.Sub(u.Checked)
	if u.busy || !manual && (!u.automatic() || age >= 0 && age < 24*time.Hour) {
		return false
	}
	u.busy, u.manual, u.Checked = true, manual, now
	u.status, u.failed = "", false
	return true
}

func (u *serverUpdates) finish(release updates.Release, err error) {
	u.busy = false
	if err != nil {
		if u.manual {
			u.failed = true
			u.status = "暂时无法获取版本信息，请稍后重试。"
			if errors.Is(err, updates.ErrNetwork) {
				u.status = "无法连接 GitHub，请检查网络后重试。"
			}
		}
		return
	}
	u.Release = nil
	if updates.Newer(release.Version, u.version) || !updates.IsStable(u.version) {
		release.Notes = serverReleaseSummary(release.Notes)
		u.Release = &release
	} else {
		u.status = "已是最新版本。"
	}
}

func (u *serverUpdates) action() (label, url string) {
	switch {
	case u.busy:
		return "检查中…", ""
	case u.failed:
		return "重新检查", ""
	case u.available():
		if u.Release.DownloadURL == "" {
			return "重新检查", ""
		}
		return "下载更新", u.Release.DownloadURL
	default:
		return "检查更新", ""
	}
}
