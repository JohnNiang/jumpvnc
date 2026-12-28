package main

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/egoist/mygo"
	"github.com/jumpserver/jumpvnc/internal/updates"
)

type viewerInfo struct {
	Version    string           `json:"version"`
	ReleaseURL string           `json:"releaseURL,omitempty"`
	Automatic  bool             `json:"automatic"`
	Available  *updates.Release `json:"available,omitempty"`
}

func (m *Manager) ViewerInfo(cached string) viewerInfo {
	return viewerUpdateInfo(mygo.App.Version(), m.managed, cached)
}

func viewerUpdateInfo(version string, managed bool, cached string) viewerInfo {
	// JumpServer launches use temporary profiles and cannot share the user's
	// opt-out or the daily check timestamp.
	info := viewerInfo{Version: version, ReleaseURL: updates.InstalledReleaseURL(version)}
	info.Automatic = !managed && updates.IsStable(version)
	var r updates.Release
	if info.Automatic && json.Unmarshal([]byte(cached), &r) == nil && r.Valid(updates.Viewer) && updates.Newer(r.Version, version) {
		info.Available = &r
	}
	return info
}

type updateResult struct {
	Status  string           `json:"status"`
	Release *updates.Release `json:"release,omitempty"`
}

func (*Manager) CheckForUpdates(ctx context.Context) updateResult {
	r, err := updates.Check(ctx, updates.Viewer)
	if err != nil {
		if errors.Is(err, updates.ErrNetwork) {
			return updateResult{Status: "network"}
		}
		return updateResult{Status: "failed"}
	}
	current := mygo.App.Version()
	if updates.Newer(r.Version, current) {
		return updateResult{Status: "available", Release: &r}
	}
	if !updates.IsStable(current) {
		return updateResult{Status: "preview", Release: &r}
	}
	return updateResult{Status: "latest"}
}
