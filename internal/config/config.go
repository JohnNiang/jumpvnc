package config

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

type Config struct {
	SSH   SSH  `yaml:"ssh"`
	SFTP  SFTP `yaml:"sftp"`
	VNC   VNC  `yaml:"vnc"`
	Audit bool `yaml:"audit"`
}

type SSH struct {
	Listen             string `yaml:"listen"`
	HostKeyFile        string `yaml:"host_key_file"`
	PasswordFile       string `yaml:"password_file,omitempty"`
	AuthorizedKeysFile string `yaml:"authorized_keys_file"`
	User               string `yaml:"user"`
	AllowVNC           bool   `yaml:"allow_vnc"`
	Limits             Limits `yaml:"limits"`
}

type Limits struct {
	MaxConnections           int `yaml:"max_connections"`
	MaxChannelsPerConnection int `yaml:"max_channels_per_connection"`
	HandshakesPerMinutePerIP int `yaml:"handshakes_per_minute_per_ip"`
	HandshakeTimeoutSeconds  int `yaml:"handshake_timeout_seconds"`
	IdleTimeoutSeconds       int `yaml:"idle_timeout_seconds"`
}

type SFTP struct {
	Mode           string `yaml:"mode"`
	Root           string `yaml:"root"`
	MaxFileSizeMiB int64  `yaml:"max_file_size_mib"`
	MaxHandles     int    `yaml:"max_handles_per_session"`
	Home           bool   `yaml:"-"`
}

type VNCCompatibility struct {
	Enabled bool   `yaml:"enabled"`
	Listen  string `yaml:"listen"`
}

type VNC struct {
	Confirmation          string           `yaml:"confirmation,omitempty"`
	ConfirmSeconds        int              `yaml:"confirm_seconds,omitempty"`
	Compatibility         VNCCompatibility `yaml:"compatibility"`
	Engine                string           `yaml:"engine"`
	Listen                string           `yaml:"listen"`
	Executable            string           `yaml:"executable"`
	PasswordFile          string           `yaml:"password_file"`
	ViewOnly              bool             `yaml:"view_only"`
	StartupTimeoutSeconds int              `yaml:"startup_timeout_seconds"`
}

func (v VNC) ConfirmationEnabled() bool {
	return v.Confirmation == "always" || v.Confirmation == "interactive"
}

func (v VNC) ConfirmationSeconds() int {
	if v.ConfirmSeconds == 0 {
		return 30
	}
	return v.ConfirmSeconds
}

func Load(name string) (Config, error) {
	name, err := filepath.Abs(name)
	if err != nil {
		return Config{}, err
	}
	cfg, err := ReadSettings(name)
	if err != nil {
		return Config{}, err
	}
	return cfg.resolvePaths(name)
}

// ReadSettings decodes the configuration without opening its referenced paths.
func ReadSettings(name string) (Config, error) {
	f, err := os.Open(name)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	return decodeSettings(f)
}

func decodeSettings(input io.Reader) (Config, error) {
	cfg, err := parseSettings(input)
	if err != nil {
		return Config{}, err
	}
	return cfg.validateSettings()
}

func parseSettings(input io.Reader) (Config, error) {
	cfg := Config{
		Audit: true,
		SSH: SSH{
			Listen: "0.0.0.0:5922",
			Limits: Limits{
				MaxConnections: 32, MaxChannelsPerConnection: 8, HandshakesPerMinutePerIP: 30,
				HandshakeTimeoutSeconds: 10, IdleTimeoutSeconds: 1800,
			},
		},
		SFTP: SFTP{Mode: "disabled", Root: "~", MaxFileSizeMiB: 1024, MaxHandles: 64},
		VNC:  VNC{Engine: "external", Listen: "127.0.0.1:5900", StartupTimeoutSeconds: 15},
	}

	decoder := yaml.NewDecoder(input)
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("expected a single YAML document")
	}
	return cfg, nil
}

func (cfg Config) validateSettings() (Config, error) {
	if cfg.VNC.Compatibility.Enabled && cfg.VNC.Compatibility.Listen == "" {
		host, port, err := net.SplitHostPort(cfg.SSH.Listen)
		number, portErr := strconv.Atoi(port)
		if err != nil || portErr != nil || number < 1 || number >= 65535 {
			return Config{}, errors.New("automatic VNC compatibility port requires an SSH port between 1 and 65534")
		}
		cfg.VNC.Compatibility.Listen = net.JoinHostPort(host, strconv.Itoa(number+1))
	}

	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (cfg Config) resolvePaths(name string) (Config, error) {
	dir := filepath.Dir(name)
	for _, value := range []*string{&cfg.SSH.HostKeyFile, &cfg.SSH.AuthorizedKeysFile, &cfg.SSH.PasswordFile, &cfg.VNC.PasswordFile} {
		if *value != "" && !filepath.IsAbs(*value) {
			*value = filepath.Join(dir, *value)
		}
	}
	if executable := cfg.VNC.Executable; executable != "" && !filepath.IsAbs(executable) && (cfg.VNC.Engine == "ultravnc" || cfg.VNC.Engine == "libvncserver" || filepath.Base(executable) != executable) {
		cfg.VNC.Executable = filepath.Join(dir, executable)
	}

	if cfg.SFTP.Mode != "disabled" {
		root, err := cfg.SFTP.RootDirectory(name)
		if err != nil {
			return Config{}, err
		}
		protected := []string{name, cfg.SSH.HostKeyFile, cfg.SSH.AuthorizedKeysFile, cfg.SSH.PasswordFile}
		if cfg.SSH.AllowVNC {
			protected = append(protected, cfg.VNC.PasswordFile)
		}
		if c := cfg.VNC; cfg.SSH.AllowVNC && filepath.IsAbs(c.Executable) {
			protected = append(protected, c.Executable)
			if c.Engine == "ultravnc" {
				executable, err := filepath.EvalSymlinks(c.Executable)
				if err != nil {
					return Config{}, err
				}
				dir := filepath.Dir(executable)
				protected = append(protected, filepath.Join(dir, "ultravnc.ini"), filepath.Join(dir, "ultravnc.portable"))
			}
		}
		for _, file := range protected {
			if file == "" {
				continue
			}
			resolved, err := filepath.EvalSymlinks(file)
			if err != nil {
				return Config{}, err
			}
			if rel, err := filepath.Rel(root, resolved); err == nil && filepath.IsLocal(rel) {
				return Config{}, fmt.Errorf("sftp.root contains protected file %q", file)
			}
		}
		cfg.SFTP.Root = root
		if home, err := os.UserHomeDir(); err == nil {
			if resolved, err := filepath.EvalSymlinks(home); err == nil {
				cfg.SFTP.Home = samePath(root, resolved)
			}
		}
	} else if cfg.SFTP.Root != "" && !filepath.IsAbs(cfg.SFTP.Root) {
		cfg.SFTP.Root = filepath.Join(dir, cfg.SFTP.Root)
	}
	return cfg, nil
}

// RootDirectory resolves the configured SFTP path relative to the YAML file.
func (s SFTP) RootDirectory(name string) (string, error) {
	root := s.Root
	if root == "" || root == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("SFTP home directory: %w", err)
		}
		root = home
	}
	if !filepath.IsAbs(root) {
		name, err := filepath.Abs(name)
		if err != nil {
			return "", err
		}
		root = filepath.Join(filepath.Dir(name), root)
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("sftp.root: %w", err)
	}
	return resolved, nil
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func (c Config) validate() error {
	switch c.VNC.Confirmation {
	case "", "never":
	case "always", "interactive":
		if c.VNC.Compatibility.Enabled || !c.SSH.AllowVNC || c.VNC.Engine != "libvncserver" {
			return errors.New("连接确认需要内置桌面服务，请先关闭普通 VNC 兼容模式")
		}
	default:
		return errors.New("invalid vnc.confirmation")
	}
	switch c.VNC.ConfirmSeconds {
	case 0, 15, 30, 60:
	default:
		return errors.New("invalid vnc.confirm_seconds")
	}
	if _, _, err := net.SplitHostPort(c.SSH.Listen); err != nil {
		return fmt.Errorf("ssh.listen: %w", err)
	}
	if strings.TrimSpace(c.SSH.User) != c.SSH.User || c.SSH.User == "" || c.SSH.HostKeyFile == "" || (c.SSH.AuthorizedKeysFile == "") == (c.SSH.PasswordFile == "") {
		return errors.New("configure one SSH login method and a host key for the SSH user")
	}
	if c.SSH.PasswordFile != "" && (c.SSH.User != "vncuser" || c.VNC.Compatibility.Enabled || (c.SSH.AllowVNC && (c.VNC.Engine != "libvncserver" || c.VNC.PasswordFile != ""))) {
		return errors.New("password-based SVNC requires vncuser and a managed loopback desktop without a separate VNC password")
	}
	l := c.SSH.Limits
	if l.MaxConnections < 1 || l.MaxConnections > 1024 || l.MaxChannelsPerConnection < 1 || l.MaxChannelsPerConnection > 64 ||
		l.HandshakesPerMinutePerIP < 1 || l.HandshakesPerMinutePerIP > 10000 ||
		l.HandshakeTimeoutSeconds < 1 || l.HandshakeTimeoutSeconds > 120 || l.IdleTimeoutSeconds < 1 || l.IdleTimeoutSeconds > 86400 {
		return errors.New("ssh.limits values out of range")
	}
	switch c.SFTP.Mode {
	case "disabled", "read_only", "write_only", "read_write":
	default:
		return errors.New("sftp.mode must be disabled, read_only, write_only or read_write")
	}
	if c.SFTP.Mode != "disabled" && (c.SFTP.MaxFileSizeMiB < 1 || c.SFTP.MaxFileSizeMiB > 1048576 || c.SFTP.MaxHandles < 1 || c.SFTP.MaxHandles > 256) {
		return errors.New("SFTP needs max_file_size_mib between 1 and 1048576, and max_handles_per_session between 1 and 256")
	}
	if !c.SSH.AllowVNC && c.SFTP.Mode == "disabled" {
		return errors.New("enable at least one of SSH desktop forwarding and SFTP")
	}
	host, port, err := net.SplitHostPort(c.VNC.Listen)
	number, portErr := strconv.Atoi(port)
	if err != nil || host != "127.0.0.1" || portErr != nil || number < 1 || number > 65535 || strconv.Itoa(number) != port {
		return errors.New("vnc.listen must be 127.0.0.1 with a numeric TCP port")
	}
	if compat := c.VNC.Compatibility; compat.Enabled {
		if !c.SSH.AllowVNC {
			return errors.New("VNC compatibility requires ssh.allow_vnc")
		}
		_, compatPort, err := net.SplitHostPort(compat.Listen)
		compatNumber, portErr := strconv.Atoi(compatPort)
		_, sshPort, _ := net.SplitHostPort(c.SSH.Listen)
		if err != nil || portErr != nil || compatNumber < 1 || compatNumber > 65535 || strconv.Itoa(compatNumber) != compatPort {
			return errors.New("vnc.compatibility.listen must have a numeric TCP port between 1 and 65535")
		}
		if compatPort == sshPort || compatPort == port {
			return errors.New("VNC compatibility port must differ from the SSH and backend ports")
		}
	}
	if c.VNC.StartupTimeoutSeconds < 1 || c.VNC.StartupTimeoutSeconds > 120 {
		return errors.New("vnc.startup_timeout_seconds must be between 1 and 120")
	}
	switch c.VNC.Engine {
	case "external":
		if c.VNC.Executable != "" || c.VNC.PasswordFile != "" || c.VNC.ViewOnly {
			return errors.New("configure executable, authentication and view-only policy in the external VNC server")
		}
	case "tigervnc":
		if c.VNC.PasswordFile == "" {
			return errors.New("vnc.password_file is required for TigerVNC")
		}
	case "ultravnc":
		if c.VNC.Executable == "" || c.VNC.PasswordFile != "" {
			return errors.New("UltraVNC requires vnc.executable and uses the adjacent ultravnc.ini for authentication")
		}
	case "libvncserver":
		if c.VNC.Executable == "" || (c.VNC.PasswordFile == "" && c.SSH.PasswordFile == "") {
			return errors.New("LibVNCServer requires vnc.executable and vnc.password_file")
		}
	default:
		return errors.New("vnc.engine must be external, tigervnc, ultravnc or libvncserver")
	}
	return nil
}
