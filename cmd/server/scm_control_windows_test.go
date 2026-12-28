package main

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/jumpserver/jumpvnc/internal/config"
)

// Runs in the logged-in user's session during explicit deployment acceptance.
func TestInstalledServiceTrayUI(t *testing.T) {
	if os.Getenv("SVNC_TEST_SERVICE_TRAY_UI") != "1" {
		t.Skip("set SVNC_TEST_SERVICE_TRAY_UI=1 in an interactive session")
	}
	if !interactiveDesktop() {
		t.Fatal("tray acceptance requires an interactive desktop")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	registration, err := installedServiceRegistration()
	if err != nil {
		t.Fatal(err)
	}
	tray := windowsTray{configPath: registration.configPath, registration: &registration}
	tray.service = newManagedService(t.Context(), windowsServiceBackend{}, func() {})
	defer tray.service.close()
	if err := tray.createWindow(); err != nil {
		t.Fatal(err)
	}
	defer destroyWindow.Call(tray.window)
	tray.icon, _, _ = loadIcon.Call(tray.instance, jumpVNCIconID)
	if tray.icon == 0 {
		t.Fatal("missing JumpVNC application icon")
	}
	tray.refreshIcon()
	defer tray.notify(nimDelete, tray.iconData())
	if !tray.notify(nimModify, tray.iconData()) {
		t.Fatal("Explorer did not register the notification icon")
	}
	if err := tray.createPanel(); err != nil {
		t.Fatal(err)
	}
	defer destroyWindow.Call(tray.panel.window)
	tray.updatePanel()
	tray.refreshPanelSettings(false)
	tray.showConnections(true)
	if tray.panel.remote.list == 0 || tray.panel.remote.disconnect == 0 || tray.panel.status == 0 {
		t.Fatal("missing remote connections or service status")
	}
	enabled := func(control uintptr) bool {
		value, _, _ := user32.NewProc("IsWindowEnabled").Call(control)
		return value != 0
	}
	if !tray.canConfigure() {
		for _, id := range []uintptr{
			idRemoteBack, idSectionAccess, idSectionService, idSectionFiles, idSectionConfirm, idConfirmMode, idConfirmSeconds, idConfirmSave, idSectionAdvanced,
			idSectionSSH, idSectionPassword, idRootInput, idPasswordInput, menuConfig,
		} {
			if installedControl(tray.panel.window, id) != 0 {
				t.Fatalf("unelevated tray created settings control %d", id)
			}
			sendMessage.Call(tray.panel.window, wmCommand, id, 0)
			if !tray.panel.remote.visible || tray.panel.layout.current != menuConnections {
				t.Fatalf("command %d opened settings without elevation", id)
			}
		}
	} else {
		sendMessage.Call(tray.panel.window, wmCommand, idRemoteBack, 0)
		if tray.panel.layout.current != idSectionAccess {
			t.Fatal("administrator cannot open settings")
		}
		p := &tray.panel
		sendMessage.Call(p.window, wmCommand, idSectionConfirm, 0)
		if p.layout.current != idSectionConfirm || p.confirmMode == 0 || p.confirmSeconds == 0 {
			t.Fatal("administrator cannot open confirmation settings")
		}
		var hints [3]string
		for _, mode := range []uintptr{0, 1, 2, 0} {
			sendMessage.Call(p.confirmMode, cbSetCurSel, mode, 0)
			sendMessage.Call(p.window, wmCommand, idConfirmMode|cbnSelChange<<16, p.confirmMode)
			hints[mode] = controlText(p.confirmHint)
			if enabled(p.confirmSeconds) != (mode != 0) || hints[mode] == "" {
				t.Fatalf("mode %d: timeout enabled=%t, hint=%q", mode, enabled(p.confirmSeconds), hints[mode])
			}
		}
		if hints[0] == hints[1] || hints[1] == hints[2] || hints[0] == hints[2] {
			t.Fatalf("expected distinct hints for each mode, got %q", hints)
		}
		if !enabled(tray.panel.passwordInput) {
			t.Fatal("administrator cannot configure the service password")
		}
		cfg, err := config.ReadSettings(registration.configPath)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.SFTP.Mode != "disabled" && (!enabled(tray.panel.rootInput) || !enabled(tray.panel.rootBrowse)) {
			t.Fatal("administrator cannot configure the enabled SFTP root")
		}
	}
	t.Logf("notification icon and management controls passed; administrator=%t", tray.canConfigure())
}

func TestParseServiceRegistration(t *testing.T) {
	for _, tc := range []struct{ command, want string }{
		{`"C:\Program Files\JumpVNC\bin\jumpvnc-server.exe" -service -config "C:\Program Files\JumpVNC\service.yaml"`, `C:\Program Files\JumpVNC\service.yaml`},
		{`C:\svnc\jumpvnc-server.exe -config=C:\svnc\service.yaml -service`, `C:\svnc\service.yaml`},
		{`C:\svnc\jumpvnc-server.exe -service -config service.yaml`, ""},
		{`C:\svnc\jumpvnc-server.exe -config C:\svnc\config.yaml`, ""},
		{`C:\svnc\jumpvnc-server.exe -service`, ""},
	} {
		got, err := parseServiceRegistration(tc.command)
		if got.configPath != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%q: got %+v, %v", tc.command, got, err)
		}
	}
}

// Explicit deployment acceptance only: never stops an installed service in a normal test run.
func TestInstalledWindowsServiceManagement(t *testing.T) {
	if os.Getenv("SVNC_TEST_MANAGED_SERVICE") != "1" {
		t.Skip("set SVNC_TEST_MANAGED_SERVICE=1 for deployment acceptance")
	}
	registration, err := installedServiceRegistration()
	if err != nil || registration.configPath == "" {
		t.Fatalf("registered configuration: %v", err)
	}
	service, err := openManagedWindowsService(windows.SERVICE_QUERY_STATUS)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	before, err := service.Query()
	if err != nil {
		t.Fatal(err)
	}
	updates := make(chan struct{}, 4)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	s := newManagedService(ctx, windowsServiceBackend{}, func() { updates <- struct{}{} })
	if s.currentState() != serviceRunning {
		t.Fatal("acceptance requires an initially running service")
	}
	s.close()
	after, err := service.Query()
	if err != nil || before.ProcessId != after.ProcessId {
		t.Fatal("closing the manager interrupted the running service")
	}
	s = newManagedService(ctx, windowsServiceBackend{}, func() { updates <- struct{}{} })
	defer s.close()
	t.Cleanup(func() {
		restore, done := context.WithTimeout(context.Background(), 30*time.Second)
		defer done()
		if err := (windowsServiceBackend{}).start(restore); err != nil {
			t.Error(err)
		}
	})
	await := func() {
		t.Helper()
		select {
		case <-updates:
		case <-time.After(50 * time.Second):
			t.Fatal("SCM operation timed out")
		}
		s.update()
	}
	s.stop(false)
	await()
	if s.currentState() != serviceStopped || s.currentError() != nil {
		t.Fatalf("stop: %v", s.currentError())
	}
	s.start()
	await()
	if s.currentState() != serviceRunning || s.currentError() != nil {
		t.Fatalf("start: %v", s.currentError())
	}
	s.stop(true)
	await()
	if s.currentState() != serviceRunning || s.currentError() != nil {
		t.Fatalf("restart: %v", s.currentError())
	}
	s.close()
	after, err = service.Query()
	if err != nil || after.ProcessId == 0 {
		t.Fatal("exiting the manager stopped the service")
	}
	t.Log("SCM stop/start/restart passed; closing the tray leaves the service running")
}
