package main

import (
	"testing"
	"time"

	"github.com/jumpserver/jumpvnc/internal/updates"
)

func TestServerUpdateSchedule(t *testing.T) {
	now := time.Now()
	u := newServerUpdates("v1.2.9", serverUpdatePrefs{})
	if u.delay(now) != 10*time.Second || !u.begin(now, false) || u.begin(now, true) || u.delay(now) != 0 {
		t.Fatal("unexpected start delay or concurrent checks")
	}
	u.finish(updates.Release{}, updates.ErrNetwork)
	if u.failed || u.status != "" {
		t.Fatal("background error should stay silent")
	}
	u = newServerUpdates(u.version, u.serverUpdatePrefs)
	if u.delay(now.Add(time.Hour)) != 23*time.Hour || u.begin(now.Add(time.Hour), false) ||
		!u.begin(now.Add(24*time.Hour), false) {
		t.Fatal("daily limit not preserved across restarts")
	}
	u.finish(updates.Release{Version: "v1.2.10", URL: "https://github.com/jumpserver/jumpvnc/releases/tag/v1.2.10"}, nil)
	u = newServerUpdates(u.version, u.serverUpdatePrefs)
	if !u.unread() {
		t.Fatal("cached release missing")
	}
	u.Seen = u.Release.Version
	if u.unread() || !u.available() {
		t.Fatal("viewing the release should clear only the badge")
	}
	u.Release.DownloadURL = "https://github.com/jumpserver/jumpvnc/releases/download/v1.2.10/jumpvnc-viewer-windows-amd64-setup.exe"
	if newServerUpdates(u.version, u.serverUpdatePrefs).Release != nil {
		t.Fatal("accepted cached Viewer installer")
	}
}

func TestServerManualUpdates(t *testing.T) {
	now := time.Now()
	for _, version := range []string{"开发版", "未知", "v1.0.1-rc1", "v1.0.0（本地修改）"} {
		u := newServerUpdates(version, serverUpdatePrefs{})
		if u.delay(now) != 0 || u.begin(now, false) || !u.begin(now, true) {
			t.Fatal("unexpected background check or no manual check", version)
		}
	}
	u := newServerUpdates("v1.0.0", serverUpdatePrefs{Disabled: true})
	if u.delay(now) != 0 || u.begin(now, false) || !u.begin(now, true) {
		t.Fatal("unexpected scheduling after opt-out")
	}
	u.finish(updates.Release{}, updates.ErrNetwork)
	if label, url := u.action(); !u.failed || label != "重新检查" || url != "" {
		t.Fatal("network failure must permit retry")
	}
	r := updates.Release{Version: "v1.0.1"}
	u.begin(now, true)
	u.finish(r, nil)
	if label, url := u.action(); label != "重新检查" || url != "" {
		t.Fatal("missing installer must permit retry")
	}
	r.DownloadURL = "https://github.com/jumpserver/jumpvnc/releases/download/v1.0.1/jumpvnc-server-windows-amd64-setup.exe"
	u.begin(now, true)
	u.finish(r, nil)
	if label, url := u.action(); label != "下载更新" || url != r.DownloadURL || u.unread() {
		t.Fatal("manual offer should enable download without automatic notifications")
	}
	u.begin(now, true)
	u.finish(updates.Release{Version: u.version}, nil)
	if label, url := u.action(); label != "检查更新" || url != "" || u.status != "已是最新版本。" {
		t.Fatal("stale offer after update")
	}
}
