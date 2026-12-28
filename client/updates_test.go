package main

import "testing"

func TestViewerVersionLinks(t *testing.T) {
	const cached = `{"version":"v0.1.11","url":"https://github.com/jumpserver/jumpvnc/releases/tag/v0.1.11"}`
	info := viewerUpdateInfo("0.1.10", false, cached)
	if info.ReleaseURL != "https://github.com/jumpserver/jumpvnc/releases/tag/v0.1.10" ||
		info.Available == nil || info.Available.URL != "https://github.com/jumpserver/jumpvnc/releases/tag/v0.1.11" {
		t.Fatalf("wrong installed or available release page: %+v", info)
	}
	if viewerUpdateInfo("0.1.10-dev.1", false, cached).ReleaseURL != "" {
		t.Fatal("development builds should display plain text")
	}
}

func TestViewerUpdateInfo(t *testing.T) {
	const cached = `{"version":"v0.1.12","url":"https://github.com/jumpserver/jumpvnc/releases/tag/v0.1.12"}`
	for _, tc := range []struct {
		version   string
		managed   bool
		cache     string
		automatic bool
		available bool
	}{
		{"0.1.11", false, "", true, false},
		{"0.1.11", false, cached, true, true},
		{"0.1.11", true, cached, false, false},
		{"0.1.11-dev.123", false, cached, false, false},
		{"0.1.11-rc.1", false, cached, false, false},
		{"v0.1.12", false, cached, true, false},
		{"v0.2.0", false, cached, true, false},
		{"0.1.11", false, "{", true, false},
		{"0.1.11", false, `{"version":"v0.1.12","url":"https://other.invalid"}`, true, false},
		{"0.1.11", false, `{"version":"v0.1.12","url":"https://github.com/jumpserver/jumpvnc/releases/tag/v0.1.12","downloadURL":"https://github.com/jumpserver/jumpvnc/releases/download/v0.1.12/jumpvnc-server-windows-amd64-setup.exe"}`, true, false},
	} {
		info := viewerUpdateInfo(tc.version, tc.managed, tc.cache)
		if info.Version != tc.version || info.Automatic != tc.automatic || (info.Available != nil) != tc.available {
			t.Errorf("viewerUpdateInfo(%+v) = %+v", tc, info)
		}
	}
}
