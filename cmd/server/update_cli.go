package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/jumpserver/jumpvnc/internal/updates"
)

func checkServerUpdate(ctx context.Context) error {
	release, err := updates.Check(ctx, updates.Server)
	if err != nil {
		return err
	}
	_, err = fmt.Print(serverUpdateReport(currentServerVersion(), release))
	return err
}

func serverUpdateReport(current string, release updates.Release) string {
	status := "未发现更高版本"
	if updates.Newer(release.Version, current) {
		status = "有新版本可用"
	} else if !updates.IsStable(current) {
		status = "请手动核对当前版本"
	}
	var report strings.Builder
	fmt.Fprintf(&report, "%s · %s\n当前版本: %s\n最新版本: %s\n", productName, status, current, release.Version)
	if summary := serverReleaseSummary(release.Notes); summary != "" {
		fmt.Fprintln(&report, summary)
	}
	if release.DownloadURL != "" {
		fmt.Fprintln(&report, "下载地址:", release.DownloadURL)
	} else {
		fmt.Fprintln(&report, "发布页面:", release.URL)
	}
	return report.String()
}

var (
	releaseControls = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]`)
	releaseFooter   = regexp.MustCompile(`(?i)^(## New Contributors|\*\*Full Changelog)`)
	releasePrefix   = regexp.MustCompile(`(?i)^[a-z]+\(([^)]+)\)!?:\s+`)
	releasePR       = regexp.MustCompile(`(^| )(by @\S+ in )?https://github\.com/jumpserver/jumpvnc/pull/[0-9]+$`)
)

// GitHub's generated notes are untrusted text shared by the terminal and the
// Windows panel. Keep a bounded preview without PR attributions or controls.
func serverReleaseSummary(notes string) string {
	var lines []string
	for raw := range strings.SplitSeq(notes, "\n") {
		line := strings.TrimSpace(releaseControls.ReplaceAllString(raw, ""))
		if releaseFooter.MatchString(line) {
			break
		}
		// Cached bullets already contain the title, which may itself start
		// with an issue number or other Markdown punctuation.
		if title, cached := strings.CutPrefix(line, "• "); cached {
			line = title
		} else {
			line = strings.TrimLeft(line, "#*- ")
			if line == "" || strings.EqualFold(line, "What's Changed") {
				continue
			}
			if prefix := releasePrefix.FindStringSubmatch(line); prefix != nil {
				if strings.EqualFold(prefix[1], "viewer") {
					continue
				}
				line = line[len(prefix[0]):]
			}
		}
		line = strings.TrimSpace(releasePR.ReplaceAllString(line, ""))
		if line == "" {
			continue
		}
		if chars := []rune(line); len(chars) > 140 {
			line = string(chars[:139]) + "…"
		}
		lines = append(lines, "• "+line)
		if len(lines) == 5 {
			break
		}
	}
	return strings.Join(lines, "\n")
}
