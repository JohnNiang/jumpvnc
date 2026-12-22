//go:build linux

package main

import "testing"

func TestConfigureLinuxGStreamerRankSetsDefaultWhenUnset(t *testing.T) {
	env := map[string]string{}
	configureLinuxGStreamerRank(
		func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		func(k, v string) error { env[k] = v; return nil },
	)
	if got := env["GST_PLUGIN_FEATURE_RANK"]; got != defaultLinuxGStreamerRank {
		t.Fatalf("GST_PLUGIN_FEATURE_RANK = %q, want %q", got, defaultLinuxGStreamerRank)
	}
}

func TestConfigureLinuxGStreamerRankRespectsUserOverride(t *testing.T) {
	env := map[string]string{"GST_PLUGIN_FEATURE_RANK": "custom:MAX"}
	configureLinuxGStreamerRank(
		func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		func(k, v string) error { env[k] = v; return nil },
	)
	if got := env["GST_PLUGIN_FEATURE_RANK"]; got != "custom:MAX" {
		t.Fatalf("GST_PLUGIN_FEATURE_RANK = %q, want %q", got, "custom:MAX")
	}
}
