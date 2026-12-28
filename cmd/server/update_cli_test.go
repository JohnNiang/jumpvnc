package main

import (
	"strings"
	"testing"

	"github.com/jumpserver/jumpvnc/internal/updates"
)

func TestServerReleaseSummary(t *testing.T) {
	const notes = "## What's Changed\r\n\r\n" +
		"* feat(viewer): viewer only by @bot in https://github.com/jumpserver/jumpvnc/pull/42\r\n" +
		"* feat(viewer+server): shared change by @bot in https://github.com/jumpserver/jumpvnc/pull/45\r\n" +
		"- fix(server): \x1b[31m修复\x1b[0m\x00\u202e问题\n" +
		"* docs(svnc): #123 clarify setup\n" +
		"General notes\n" +
		"## New Contributors\n* @author joined\n"
	const want = "• shared change\n• 修复问题\n• #123 clarify setup\n• General notes"
	if got := serverReleaseSummary(notes); got != want {
		t.Fatalf("unexpected release notes: %q", got)
	}
	if got := serverReleaseSummary(want); got != want {
		t.Fatalf("cached summary changed: %q", got)
	}
	if got := serverReleaseSummary("* docs(viewer): UI\n**Full Changelog**: link"); got != "" {
		t.Fatalf("unexpected viewer-only summary: %q", got)
	}
}

func TestServerReleaseSummaryLimit(t *testing.T) {
	long := strings.Repeat("字", 150)
	got := serverReleaseSummary(strings.Repeat(long+"\n", 6))
	if lines := strings.Split(got, "\n"); len(lines) != 5 || lines[0] != "• "+strings.Repeat("字", 139)+"…" {
		t.Fatalf("unbounded or truncated within a character: %q", got)
	}
}

func TestServerUpdateReport(t *testing.T) {
	r := updates.Release{
		Version:     "v0.1.12",
		URL:         "https://github.com/jumpserver/jumpvnc/releases/tag/v0.1.12",
		DownloadURL: "https://github.com/jumpserver/jumpvnc/releases/download/v0.1.12/jumpvnc-server-linux-amd64.tar.gz",
		Notes:       "* fix(server): setup",
	}
	got := serverUpdateReport("v0.1.11", r)
	for _, want := range []string{"有新版本可用", "当前版本: v0.1.11", "最新版本: v0.1.12", "• setup", r.DownloadURL} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	r.DownloadURL = ""
	for current, status := range map[string]string{"v0.1.12": "未发现更高版本", "开发版": "请手动核对当前版本"} {
		got = serverUpdateReport(current, r)
		if !strings.Contains(got, status) || !strings.Contains(got, r.URL) {
			t.Errorf("incorrect report for %s: %q", current, got)
		}
	}
}
