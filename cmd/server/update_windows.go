package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jumpserver/jumpvnc/internal/updates"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type aboutPage struct {
	tab, version, check, automatic, hint, status, release, notes uintptr
	unread, download, failed                                     bool
}

type updateResponse struct {
	release updates.Release
	err     error
}

// Only the tray thread touches the controls, registry and update state.
type trayUpdates struct {
	serverUpdates
	key     registry.Key
	ctx     context.Context
	cancel  context.CancelFunc
	pending <-chan updateResponse
}

func (t *windowsTray) initUpdates(ctx context.Context) {
	u := &t.updates
	u.ctx = ctx
	var prefs serverUpdatePrefs
	key, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\JumpVNC\Server`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err == nil {
		u.key = key
		raw, _, readErr := key.GetStringValue("UpdateCheck")
		switch {
		case readErr == nil:
			err = json.Unmarshal([]byte(raw), &prefs)
		case !errors.Is(readErr, registry.ErrNotExist):
			err = readErr
		}
	}
	if err != nil {
		// Never silently re-enable checks when the opt-out cannot be read.
		prefs = serverUpdatePrefs{Disabled: true}
	}
	u.serverUpdates = newServerUpdates(t.serverVersion(), prefs)
	t.scheduleUpdate()
}

func (u *trayUpdates) save() error {
	if u.key == 0 {
		return windows.ERROR_ACCESS_DENIED
	}
	raw, err := json.Marshal(u.serverUpdatePrefs)
	if err != nil {
		return err
	}
	return u.key.SetStringValue("UpdateCheck", string(raw))
}

func (t *windowsTray) scheduleUpdate() {
	killTimer.Call(t.window, updateCheckTimer)
	if delay := t.updates.delay(time.Now()); delay > 0 {
		setTimer.Call(t.window, updateCheckTimer, uintptr(delay.Milliseconds()), 0)
	}
}

func (t *windowsTray) stopUpdates() {
	killTimer.Call(t.window, updateCheckTimer)
	if t.updates.cancel != nil {
		t.updates.cancel()
	}
	if t.updates.key != 0 {
		t.updates.key.Close()
	}
}

func (t *windowsTray) checkForUpdates(manual bool) {
	u := &t.updates
	if !u.begin(time.Now(), manual) {
		t.scheduleUpdate()
		return
	}
	killTimer.Call(t.window, updateCheckTimer)
	if updates.IsStable(u.version) {
		_ = u.save()
	}
	t.refreshAbout()
	ctx, cancel := context.WithCancel(u.ctx)
	result := make(chan updateResponse, 1)
	u.pending, u.cancel = result, cancel
	window := t.window
	go func() {
		release, err := updates.Check(ctx, updates.Server)
		result <- updateResponse{release, err}
		if ctx.Err() == nil {
			postMessage.Call(window, wmReleaseChecked, 0, 0)
		}
	}()
}

func (t *windowsTray) finishUpdateCheck() {
	u := &t.updates
	select {
	case result := <-u.pending:
		u.cancel()
		u.pending, u.cancel = nil, nil
		u.finish(result.release, result.err)
	default:
		return
	}
	t.refreshAbout()
	if updates.IsStable(u.version) {
		_ = u.save()
	}
	t.scheduleUpdate()
	t.refreshIcon()
}

func (t *windowsTray) showAbout() {
	killTimer.Call(t.panel.window, remoteTimer)
	t.panel.remote.visible = false
	t.setPanelPage(menuAbout)
	if t.updates.unread() {
		t.updates.Seen = t.updates.Release.Version
		_ = t.updates.save()
		t.refreshIcon()
	}
	t.refreshAbout()
}

func (t *windowsTray) refreshAbout() {
	if t.panel.window == 0 {
		return
	}
	u, a := &t.updates, &t.panel.about
	if t.panel.layout.current == menuAbout {
		if visible, _, _ := isWindowVisible.Call(t.panel.window); visible != 0 && u.unread() {
			u.Seen = u.Release.Version
		}
	}
	a.unread = u.unread()
	user32.NewProc("InvalidateRect").Call(a.tab, 0, 0)
	if t.panel.layout.current != menuAbout {
		return
	}
	setControlEnabled(a.automatic, updates.IsStable(u.version) && u.key != 0)
	hint := "每天检查一次，不会自动安装。"
	if !updates.IsStable(u.version) {
		hint = "仅正式版支持自动检查。"
	} else if u.key == 0 {
		hint = "无法保存自动检查设置，请手动检查。"
	}
	setControlText(a.hint, hint)
	checked := uintptr(0)
	if u.automatic() {
		checked = 1
	}
	sendMessage.Call(a.automatic, 0x00f1, checked, 0) // BM_SETCHECK
	label, url := u.action()
	a.download, a.failed = url != "", u.failed
	setControlText(a.check, label)
	setControlEnabled(a.check, !u.busy)
	status, notes, version := u.status, "", ""
	if u.Release != nil && !u.failed {
		version = u.Release.Version
		status = "最新正式版"
		if u.available() {
			status = "发现新版本"
		}
		notes = strings.ReplaceAll(u.Release.Notes, "\n", "\r\n")
		if notes == "" {
			notes = "此版本暂无更新说明。"
		}
		if u.available() && u.Release.DownloadURL == "" {
			notes = "暂无匹配的安装包，请稍后重试。\r\n" + notes
		}
	}
	show := uintptr(swHide)
	width := uintptr(652)
	if version != "" {
		show = windows.SW_SHOWNA
		width = 74
		t.panel.layout.sizeVersionLink(a.release, version)
	}
	user32.NewProc("SetWindowPos").Call(a.status, 0, 0, 0, width, 26, 0x16)
	setControlText(a.status, status)
	setControlText(a.release, version)
	setControlText(a.notes, notes)
	showWindow.Call(a.release, show)
	showWindow.Call(a.notes, show)
}

func (t *windowsTray) handleUpdateCommand(id uintptr) {
	u := &t.updates
	var url string
	switch id {
	case idAutomaticUpdate:
		if !updates.IsStable(u.version) || u.key == 0 {
			return
		}
		u.Disabled = !u.Disabled
		if err := u.save(); err != nil {
			u.Disabled = !u.Disabled
			showTrayError(t.panel.window, "无法保存自动检查设置", err)
		}
		if u.Disabled && u.busy && !u.manual {
			u.cancel()
			u.cancel, u.pending, u.busy = nil, nil, false
		}
		t.refreshAbout()
		t.scheduleUpdate()
		t.refreshIcon()
		return
	case idCheckUpdate:
		if u.busy {
			return
		}
		_, url = u.action()
		if url == "" {
			t.checkForUpdates(true)
			return
		}
	case idUpdateVersion:
		url = updates.InstalledReleaseURL(u.version)
	case idReleaseVersion:
		if u.Release != nil && !u.failed {
			url = u.Release.URL
		}
	}
	if url == "" {
		return
	}
	if err := windows.ShellExecute(windows.Handle(t.panel.window), windows.StringToUTF16Ptr("open"),
		windows.StringToUTF16Ptr(url), nil, nil, windows.SW_SHOWNORMAL); err != nil {
		showTrayError(t.panel.window, "无法打开浏览器", err)
	}
}
