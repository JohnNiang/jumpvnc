package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

type panelReleaseTransport struct{}

func (panelReleaseTransport) RoundTrip(*http.Request) (*http.Response, error) {
	const response = `{"tag_name":"v0.1.11","assets":[{"name":"jumpvnc-server-windows-amd64-setup.exe"}],
		"body":"## What's Changed\n* feat(viewer+server): 文件传输前显示目录权限和单文件大小限制\n* fix(server): 修复 Windows 文件标识读取问题"}`
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
}

// Exercise the real native window in an interactive test session without
// installing a service or reading the user's settings and credentials.
func TestUpdatePanel(t *testing.T) {
	path := os.Getenv("JUMPVNC_UPDATE_SCREENSHOT")
	if path == "" {
		t.Skip("requires an interactive Windows desktop")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	keyPath := fmt.Sprintf(`Software\JumpVNC-PanelTest-%d`, os.Getpid())
	key, exists, err := registry.CreateKey(registry.CURRENT_USER, keyPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil || exists {
		t.Fatalf("create isolated test key: %v", err)
	}
	defer registry.DeleteKey(registry.CURRENT_USER, keyPath)
	original := http.DefaultTransport
	http.DefaultTransport = panelReleaseTransport{}
	defer func() { http.DefaultTransport = original }()

	tray := windowsTray{service: newTrayService(t.Context(), nil, nil)}
	tray.updates = trayUpdates{ctx: t.Context(), key: key, serverUpdates: newServerUpdates("v0.1.10", serverUpdatePrefs{})}
	if err := tray.createWindow(); err != nil {
		t.Fatal(err)
	}
	defer destroyWindow.Call(tray.window)
	defer tray.notify(nimDelete, tray.iconData())
	defer tray.stopUpdates()
	if err := tray.createPanel(); err != nil {
		t.Fatal(err)
	}
	defer destroyWindow.Call(tray.panel.window)
	tray.openPanel()
	click := func(h uintptr) { sendMessage.Call(h, 0x00f5, 0, 0) } // BM_CLICK
	p := &tray.panel.about
	click(p.tab)
	visible := func(h uintptr) bool {
		shown, _, _ := isWindowVisible.Call(h)
		return shown != 0
	}
	if !visible(p.version) || controlText(p.version) != "v0.1.10" || visible(p.release) {
		t.Fatal("expected only the installed version link before an update check")
	}
	if tray.panel.layout.current != menuAbout || controlText(p.check) != "检查更新" {
		t.Fatal("missing initial update action")
	}
	click(p.automatic)
	if tray.updates.automatic() {
		t.Fatal("could not turn off automatic checks")
	}
	click(p.automatic)
	if !tray.updates.automatic() {
		t.Fatal("could not restore automatic checks")
	}
	click(p.check)
	if controlText(p.check) != "检查中…" {
		t.Fatal("missing pending state")
	}
	for deadline := time.Now().Add(5 * time.Second); tray.updates.busy && time.Now().Before(deadline); {
		tray.finishUpdateCheck()
		time.Sleep(10 * time.Millisecond)
	}
	if label, url := tray.updates.action(); label != "下载更新" || !strings.HasSuffix(url, "/v0.1.11/jumpvnc-server-windows-amd64-setup.exe") ||
		controlText(p.check) != label || controlText(p.status) != "发现新版本" ||
		!visible(p.release) || controlText(p.release) != "v0.1.11" || controlText(p.version) != "v0.1.10" ||
		!strings.Contains(controlText(p.notes), "目录权限") {
		t.Fatalf("unexpected offer: %q %q %q", label, url, controlText(p.status))
	}
	writeInstalledPanelScreenshot(t, tray.panel.window, path)
	tray.updates.Release = nil
	tray.refreshAbout()
	if visible(p.release) || visible(p.notes) || !visible(p.version) {
		t.Fatal("stale version link or missing installed version after clearing the offer")
	}
	click(installedControl(tray.panel.window, menuConnections))
	if tray.panel.layout.current != menuConnections || !tray.panel.remote.visible {
		t.Fatal("failed to return to connections")
	}
}
