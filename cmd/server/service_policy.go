package main

import (
	"fmt"
	"path/filepath"

	"github.com/jumpserver/jumpvnc/internal/config"
	"github.com/jumpserver/jumpvnc/internal/sshgateway"
)

// A service may expose an explicitly scoped file directory. Its account's
// HOME is not the interactive desktop user's HOME (LocalSystem has its own
// system profile), so the foreground-mode default must not silently apply.
func validateServiceBackend(cfg config.Config) error {
	if !cfg.SSH.AllowVNC || cfg.VNC.Engine != "libvncserver" || cfg.VNC.Compatibility.Enabled {
		return fmt.Errorf("service mode requires ssh.allow_vnc, the libvncserver backend, and disabled plain VNC compatibility")
	}
	if cfg.SFTP.Mode != "disabled" &&
		(cfg.SFTP.Home || !filepath.IsAbs(cfg.SFTP.Root)) {
		return fmt.Errorf("service SFTP requires an explicit root directory outside the service account's HOME")
	}
	return nil
}

// An empty decision requires the person at the console to answer.
func consoleDecision(mode string, active, known bool) sshgateway.Decision {
	switch mode {
	case "", "never":
		return sshgateway.Control
	case "always", "interactive":
		if known && active {
			return ""
		}
		if known && mode == "interactive" {
			return sshgateway.Control
		}
	}
	return sshgateway.Unavailable
}
