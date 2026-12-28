// Package updates looks up official JumpVNC releases without downloading assets.
package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	latestURL = "https://api.github.com/repos/jumpserver/jumpvnc/releases/latest"
	releases  = "https://github.com/jumpserver/jumpvnc/releases/"
	maxBody   = 1 << 20
)

var ErrNetwork = errors.New("GitHub release request failed")

type Product string

const (
	Viewer Product = "viewer"
	Server Product = "server"
)

type Release struct {
	Version     string `json:"version"`
	Notes       string `json:"notes"` // Untrusted text. Never render as HTML.
	URL         string `json:"url"`
	DownloadURL string `json:"downloadURL"`
}

func versionParts(version string) ([3]uint64, bool) {
	var parts [3]uint64
	fields := strings.SplitN(strings.TrimPrefix(version, "v"), ".", len(parts)+1)
	if len(fields) != len(parts) {
		return parts, false
	}
	for i, field := range fields {
		n, err := strconv.ParseUint(field, 10, 64)
		if err != nil || len(field) > 1 && field[0] == '0' {
			return parts, false
		}
		parts[i] = n
	}
	return parts, true
}

func IsStable(version string) bool {
	_, ok := versionParts(version)
	return ok
}

// InstalledReleaseURL accepts the bare version embedded by Viewer as well as
// the release tag used by Server. Local builds have no matching release page.
func InstalledReleaseURL(version string) string {
	if !IsStable(version) {
		return ""
	}
	return releases + "tag/v" + strings.TrimPrefix(version, "v")
}

var preview = regexp.MustCompile(`^(dev|rc|alpha|beta)[0-9]*([.-][0-9A-Za-z]+)*$`)

// Newer compares a stable release with an installed version. A manual check
// can offer the final build of a preview, but cannot rank unknown builds.
func Newer(latest, current string) bool {
	core, suffix, pre := strings.Cut(current, "-")
	a, ok := versionParts(latest)
	b, known := versionParts(core)
	if !ok || !known || pre && !preview.MatchString(suffix) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return pre
}

func (p Product) valid() bool { return p == Viewer || p == Server }

func (p Product) assetName(system, arch string) string {
	switch {
	case p == Viewer && system == "darwin" && arch == "amd64":
		return "jumpvnc-viewer-macos-x64.dmg"
	case p == Viewer && system == "darwin" && arch == "arm64":
		return "jumpvnc-viewer-macos-arm64.dmg"
	case system == "windows" && arch == "amd64":
		return "jumpvnc-" + string(p) + "-windows-amd64-setup.exe"
	case system == "linux" && (arch == "amd64" || arch == "arm64"):
		return "jumpvnc-" + string(p) + "-linux-" + arch + ".tar.gz"
	}
	return ""
}

func downloadURL(version, asset string) string {
	if asset == "" {
		return ""
	}
	return releases + "download/" + version + "/" + asset
}

// Valid checks cached links against the official release for this product and platform.
func (r Release) Valid(product Product) bool {
	return product.valid() && IsStable(r.Version) && r.URL == releases+"tag/"+r.Version &&
		(r.DownloadURL == "" || r.DownloadURL == downloadURL(r.Version, product.assetName(runtime.GOOS, runtime.GOARCH)))
}

// Check returns the latest stable release, even if this platform has no package.
func Check(ctx context.Context, product Product) (Release, error) {
	if !product.valid() {
		return Release{}, errors.New("unknown JumpVNC product")
	}
	return check(ctx, product.assetName(runtime.GOOS, runtime.GOARCH), http.DefaultTransport)
}

func check(ctx context.Context, asset string, transport http.RoundTripper) (Release, error) {
	client := http.Client{
		Transport: transport,
		Timeout:   8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestURL, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("User-Agent", "JumpVNC")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return Release{}, ctx.Err()
		}
		return Release{}, ErrNetwork
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("GitHub release request returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return Release{}, ErrNetwork
	}
	var latest struct {
		Tag        string `json:"tag_name"`
		Body       string `json:"body"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"assets"`
	}
	if len(data) > maxBody || json.Unmarshal(data, &latest) != nil || latest.Draft || latest.Prerelease || !IsStable(latest.Tag) {
		return Release{}, errors.New("invalid JumpVNC release")
	}
	// Ignore remote links. Only a validated tag and our own filename enter URLs.
	r := Release{Version: latest.Tag, Notes: strings.TrimSpace(latest.Body), URL: releases + "tag/" + latest.Tag}
	for _, file := range latest.Assets {
		if file.Name == asset && (file.State == "" || file.State == "uploaded") {
			r.DownloadURL = downloadURL(latest.Tag, asset)
			break
		}
	}
	return r, nil
}
