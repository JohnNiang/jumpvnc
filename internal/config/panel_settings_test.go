package config

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestFilePanelCannotExposeConfigurationOrCredentials(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "config.yaml")
	original := []byte("ssh:\n  user: user\n  host_key_file: host\n  authorized_keys_file: keys\n  allow_vnc: true\nsftp:\n  mode: disabled\n")
	for _, file := range []string{"host", "keys"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(name, original, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := WithSFTPSettings(name, original, "read_write", dir); err == nil {
		t.Fatal("enabled file access to the configuration and credential directory")
	}
	root := t.TempDir()
	for _, mode := range []string{"read_write", "read_only", "write_only", "disabled"} {
		updated, err := WithSFTPSettings(name, original, mode, root)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := decodeSettings(bytes.NewReader(updated))
		if err != nil || cfg.SFTP.Mode != mode || cfg.SFTP.Root != root || cfg.SSH.User != "user" || !cfg.SSH.AllowVNC {
			t.Fatalf("unexpected file-access edit for %s", mode)
		}
	}
}

func TestConfirmationSettings(t *testing.T) {
	original := []byte("ssh:\n  user: vncuser\n  host_key_file: host\n  password_file: password\n  allow_vnc: true\nvnc:\n  engine: libvncserver\n  executable: backend\n")
	for _, mode := range []string{"never", "always", "interactive"} {
		for _, seconds := range []int{15, 30, 60} {
			data, err := WithConfirmation(original, mode, seconds)
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := decodeSettings(bytes.NewReader(data))
			if err != nil || cfg.VNC.Confirmation != mode || cfg.VNC.ConfirmSeconds != seconds || cfg.SSH.PasswordFile != "password" {
				t.Fatalf("settings round trip: %s %v", data, err)
			}
			original = data
		}
	}
	if _, err := WithConfirmation(original, "sometimes", 30); err == nil {
		t.Fatal("accepted unknown mode")
	}
	if _, err := WithConfirmation(original, "always", 10); err == nil {
		t.Fatal("accepted unsupported duration")
	}
	if _, err := WithVNCCompatibility(original, true); err == nil {
		t.Fatal("raw VNC bypassed confirmation")
	}
}
