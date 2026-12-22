//go:build linux

package main

import (
	"os"

	"github.com/egoist/mygo"
)

const defaultLinuxGStreamerRank = "vah264dec:NONE,vaapih264dec:NONE,nvh264dec:NONE,nvautogpuh264dec:NONE"

// configureWebKit enables WebKitGTK's DMA-BUF renderer where the host supports
// it (avoiding a WebKitGTK 2.54+ SIGABRT in gst.gl.GLDisplay during WebCodecs
// VideoDecoder probing when DMA-BUF is forced off) and prefers GStreamer's
// software H.264 decoder when the user has not overridden plugin ranks so
// WebCodecs H.264 decoding succeeds reliably across Linux GPU drivers.
func configureWebKit() {
	mygo.App.SetDMABUFRenderer(mygo.DMABUFRendererAuto)
	configureLinuxGStreamerRank(os.LookupEnv, os.Setenv)
}

func configureLinuxGStreamerRank(lookup func(string) (string, bool), setenv func(string, string) error) {
	if _, ok := lookup("GST_PLUGIN_FEATURE_RANK"); ok {
		return
	}
	_ = setenv("GST_PLUGIN_FEATURE_RANK", defaultLinuxGStreamerRank)
}
