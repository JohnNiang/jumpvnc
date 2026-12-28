package updates

import (
	"context"
	"errors"
	"io"
	"net/http"
	"runtime"
	"strings"
	"testing"
)

func TestInstalledReleaseURL(t *testing.T) {
	const notes = "https://github.com/jumpserver/jumpvnc/releases/tag/v0.1.10"
	for _, version := range []string{"v0.1.10", "0.1.10"} {
		if got := InstalledReleaseURL(version); got != notes {
			t.Errorf("InstalledReleaseURL(%q) = %q", version, got)
		}
	}
	for _, version := range []string{"", "开发版", "v0.1.10（本地修改）", "0.1.10-dev.123", "v1.2.3/..", "v1.2.3?x"} {
		if got := InstalledReleaseURL(version); got != "" {
			t.Errorf("unexpected link %q for %q", got, version)
		}
	}
}

func TestVersions(t *testing.T) {
	for _, version := range []string{"v0.1.11", "10.20.0", "0.0.0"} {
		if !IsStable(version) {
			t.Errorf("rejected %q", version)
		}
	}
	for _, version := range []string{"", "未知", "(devel)", "v1.2", "1.2.3.4", "v1..0", "1.02.3", "+1.2.3", "v1.2.3+dirty", "1.2.3/", "v1.0.0-unknown", "v1.2.3-"} {
		if IsStable(version) || Newer(version, "0.0.0") || Newer("99.0.0", version) {
			t.Errorf("accepted unknown version %q", version)
		}
	}
	for _, tc := range []struct {
		latest, current string
		want            bool
	}{
		{"v0.1.11", "0.1.9", true},
		{"1.10.0", "v1.9.99", true},
		{"v2.0.0", "10.1.0", false},
		{"v0.1.11", "0.1.11", false},
		{"v0.1.11", "0.1.11-dev.62f5d7e", true},
		{"0.1.11", "v0.1.11-rc.1", true},
		{"0.1.11", "v0.1.12-rc1", false},
		{"v0.1.12-rc1", "0.1.11", false},
	} {
		if got := Newer(tc.latest, tc.current); got != tc.want {
			t.Errorf("Newer(%q, %q) = %v", tc.latest, tc.current, got)
		}
	}
}

func TestReleaseAssets(t *testing.T) {
	for _, tc := range []struct {
		product            Product
		system, arch, want string
	}{
		{Viewer, "darwin", "arm64", "jumpvnc-viewer-macos-arm64.dmg"},
		{Viewer, "darwin", "amd64", "jumpvnc-viewer-macos-x64.dmg"},
		{Viewer, "windows", "amd64", "jumpvnc-viewer-windows-amd64-setup.exe"},
		{Viewer, "linux", "amd64", "jumpvnc-viewer-linux-amd64.tar.gz"},
		{Viewer, "linux", "arm64", "jumpvnc-viewer-linux-arm64.tar.gz"},
		{Viewer, "windows", "arm64", ""},
		{Viewer, "freebsd", "amd64", ""},
		{Server, "windows", "amd64", "jumpvnc-server-windows-amd64-setup.exe"},
		{Server, "linux", "amd64", "jumpvnc-server-linux-amd64.tar.gz"},
		{Server, "linux", "arm64", "jumpvnc-server-linux-arm64.tar.gz"},
		{Server, "windows", "arm64", ""},
		{Server, "darwin", "arm64", ""},
		{Server, "darwin", "amd64", ""},
	} {
		if got := tc.product.assetName(tc.system, tc.arch); got != tc.want {
			t.Errorf("%s %s/%s got %q, want %q", tc.product, tc.system, tc.arch, got, tc.want)
		}
	}
}

func TestCachedRelease(t *testing.T) {
	const tagURL = "https://github.com/jumpserver/jumpvnc/releases/tag/v1.2.3"
	r := Release{Version: "v1.2.3", URL: tagURL}
	if !r.Valid(Viewer) || !r.Valid(Server) {
		t.Fatal("release without download link rejected")
	}
	if r.Valid("other") {
		t.Fatal("unknown product accepted")
	}
	for _, product := range []Product{Viewer, Server} {
		r.DownloadURL = downloadURL(r.Version, product.assetName(runtime.GOOS, runtime.GOARCH))
		if !r.Valid(product) {
			t.Errorf("%s release with local build rejected", product)
		}
		if r.DownloadURL != "" && r.Valid(Viewer) && r.Valid(Server) {
			t.Errorf("%s package accepted for both products", product)
		}
	}
	r.DownloadURL = downloadURL(r.Version, Viewer.assetName(runtime.GOOS, runtime.GOARCH))
	for _, bad := range []Release{
		{Version: "v1.2.3-rc1", URL: tagURL + "-rc1"},
		{Version: "v1.2.4", URL: tagURL},
		{Version: r.Version, URL: "https://other.invalid"},
		{Version: r.Version, URL: tagURL, DownloadURL: "https://other.invalid"},
		{Version: r.Version, URL: tagURL, DownloadURL: r.DownloadURL + "?redirect=1"},
		{Version: r.Version, URL: tagURL, DownloadURL: releases + "download/v1.2.3/other.exe"},
	} {
		if bad.Valid(Viewer) || bad.Valid(Server) {
			t.Errorf("accepted bad cache entry %+v", bad)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestCheckUsesOfficialLinks(t *testing.T) {
	const asset = "jumpvnc-viewer-macos-x64.dmg"
	const body = `{"tag_name":"v1.2.3","body":"  <b>Notes</b>  ","html_url":"https://other.invalid",
		"assets":[{"name":"jumpvnc-viewer-macos-arm64.dmg","state":"starter"},
		          {"name":"jumpvnc-viewer-windows-amd64-setup.exe","state":"uploaded"},
		          {"name":"jumpvnc-server-windows-amd64.zip","state":"uploaded"},
		          {"name":"jumpvnc-server-linux-arm64.tar.gz","state":"uploaded"},
		          {"name":"jumpvnc-viewer-macos-x64.dmg","state":"uploaded","browser_download_url":"https://other.invalid"}]}`
	transport := roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.URL.String() != "https://api.github.com/repos/jumpserver/jumpvnc/releases/latest" ||
			req.UserAgent() != "JumpVNC" || req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
			t.Error("unexpected request")
		}
		if _, ok := req.Context().Deadline(); !ok {
			t.Error("missing request timeout")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	got, err := check(t.Context(), asset, transport)
	if err != nil || got.Version != "v1.2.3" || got.Notes != "<b>Notes</b>" ||
		got.URL != "https://github.com/jumpserver/jumpvnc/releases/tag/v1.2.3" ||
		got.DownloadURL != "https://github.com/jumpserver/jumpvnc/releases/download/v1.2.3/"+asset {
		t.Fatalf("unexpected release: %+v, %v", got, err)
	}
	got, err = check(t.Context(), Server.assetName("linux", "arm64"), transport)
	if err != nil || got.DownloadURL != releases+"download/v1.2.3/jumpvnc-server-linux-arm64.tar.gz" {
		t.Fatalf("unexpected server download: %+v, %v", got, err)
	}
	for _, name := range []string{"", "jumpvnc-viewer-macos-arm64.dmg", Server.assetName("windows", "amd64")} {
		got, err := check(t.Context(), name, transport)
		if err != nil || got.URL == "" || got.DownloadURL != "" {
			t.Fatalf("missing asset: %+v, %v", got, err)
		}
	}
}

func TestCheckRejectsInvalidReleases(t *testing.T) {
	for _, body := range []string{
		`{`, `{}`, `{"tag_name":"v1.0.0","draft":true}`, `{"tag_name":"v1.0.0","prerelease":true}`,
		`{"tag_name":"v1.0.0-rc1"}`, `{"tag_name":"v1.0.0/../other"}`,
		`{"tag_name":"v1.0.0"}` + strings.Repeat(" ", maxBody),
	} {
		_, err := check(t.Context(), "", roundTrip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		}))
		if err == nil {
			t.Errorf("accepted invalid release %.80q", body)
		}
	}
}

func TestCheckDoesNotFollowRedirects(t *testing.T) {
	calls := 0
	_, err := check(t.Context(), "", roundTrip(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://other.invalid"}}, Body: http.NoBody}, nil
	}))
	if err == nil || calls != 1 {
		t.Fatalf("redirect: calls=%d, error=%v", calls, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = check(ctx, "", roundTrip(func(req *http.Request) (*http.Response, error) {
		return nil, req.Context().Err()
	}))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestCheckNetworkError(t *testing.T) {
	_, err := check(t.Context(), "", roundTrip(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("network is unreachable")
	}))
	if !errors.Is(err, ErrNetwork) {
		t.Fatalf("expected network error, got %v", err)
	}
}
