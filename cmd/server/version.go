package main

import (
	"regexp"
	"runtime/debug"
	"strings"
)

// Go embeds a pseudo-version for builds between release tags.
var pseudoVersionSuffix = regexp.MustCompile(`[-.][0-9]{14}-([0-9a-f]{12})$`)

func currentServerVersion() string {
	info, _ := debug.ReadBuildInfo()
	return formatServerVersion(info)
}

func formatServerVersion(info *debug.BuildInfo) string {
	if info == nil {
		return "未知"
	}
	dirty := strings.HasSuffix(info.Main.Version, "+dirty")
	version := strings.TrimSuffix(info.Main.Version, "+dirty")
	revision := ""
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			dirty = dirty || setting.Value == "true"
		}
	}
	match := pseudoVersionSuffix.FindStringSubmatch(version)
	if version == "" || version == "(devel)" || match != nil {
		version = "开发版"
		if revision == "" && match != nil {
			revision = match[1]
		}
		if revision != "" {
			version += " · " + revision[:min(12, len(revision))]
		}
	}
	if dirty {
		version += "（本地修改）"
	}
	return version
}
