<div align="center">
  <a href="https://github.com/jumpserver/jumpvnc"><img src="docs/images/jumpvnc-icon.png" alt="JumpVNC" width="128" /></a>

# JumpVNC

**SSH + VNC: remote desktop and file transfer over one secure connection.**

[![License](https://img.shields.io/github/license/jumpserver/jumpvnc?label=license)](LICENSE)
[![Release](https://img.shields.io/github/v/release/jumpserver/jumpvnc?label=release)](https://github.com/jumpserver/jumpvnc/releases/latest)
[![Downloads](https://img.shields.io/github/downloads/jumpserver/jumpvnc/total?label=downloads)](https://github.com/jumpserver/jumpvnc/releases)

[English](README.md) · [中文(简体)](readmes/README.zh-hans.md) · [中文(繁體)](readmes/README.zh-hant.md)

</div>

## What is JumpVNC?

JumpVNC is a remote desktop tool developed by the JumpServer team. VNC provides desktop control, SSH provides authentication, encryption, and connection reuse, and SFTP provides file upload and download. One Viewer window covers the desktop, text clipboard synchronization, and file transfer.

Viewer apps support macOS, Windows, and Linux; server packages support Windows and Linux. JumpVNC is the product name and SVNC is the access protocol. JumpVNC can be used independently; deploying JumpServer is not required.

The Viewer interface supports English and Simplified Chinese. On first launch it follows the system language and falls back to Simplified Chinese for other languages; use **Settings** at the top right of the connection manager to change it. New desktop tabs use the selected language. The Windows server management window still uses Chinese labels, so this guide keeps those button names in Chinese with English translations.

JumpVNC is in early development. The [SVNC specification](docs/protocol.md) is a v0.1 draft and may change before v1.0.

## Screenshots

<p align="center">
  <img src="docs/images/connection-manager.png" alt="JumpVNC connection manager" width="49%" />
  <img src="docs/images/remote-desktop.png" alt="Windows desktop opened in JumpVNC" width="49%" />
</p>

## Features

| Feature | What you get |
| --- | --- |
| **Single port** | SSH carries both the VNC desktop and SFTP file transfer. Open only TCP `5922` by default. |
| **File transfer** | Browse remote directories in the desktop window, drag files in from your computer, and download selected files. No VNC file-transfer extension is required. |
| **SSH authentication** | Public key authentication, host verification, and encrypted transport. Desktop and file access are authorized separately. |
| **Shareable connections** | Export and import `.svnc` connection files. They never contain passwords, private keys, or host trust state. |
| **Video encoding** | H.264 video mode on Windows and Linux, with hardware encoding preferred and software fallback. Switch to Sharp mode for text-heavy work. |
| **Remote audio** | Windows servers stream system audio from the default playback device to the Viewer. |

Linux supports X11 and Wayland (native protocols on Hyprland/wlroots and xdg-desktop-portal + PipeWire on GNOME/KDE Plasma 6). Windows shares the physical console desktop. Multiple connections share the same desktop. Neither backend supports selecting a monitor, and Windows does not support rotated displays. Linux audio is not supported yet.

## Use cases

- **Remote work and operations**: access a desktop from macOS, Windows, or Linux, run business software, troubleshoot issues, and move text and files between machines.
- **File transfer for VNC**: upload local files and download remote files from the desktop window instead of opening a separate file-transfer tool.
- **Simpler network access**: desktop and file transfer share one TCP port, which suits environments that want fewer firewall openings and SSH public key management.
- **Headless Linux desktops**: pair the Linux server with Xvfb to provide a graphical environment for development or management tools. See [headless deployment](deployments/linux/README.md).

## Platform support

| Role | Platform | Notes |
| --- | --- | --- |
| Viewer | macOS | Separate DMG installers for Apple Silicon and Intel. |
| Viewer | Windows | amd64. Requires Microsoft Edge WebView2 Runtime. |
| Viewer | Linux | amd64 / arm64. Requires GTK 3 and WebKitGTK. |
| Server | Windows | x64, Windows 10 or later. Shares the physical console desktop. |
| Server | Linux | amd64 / arm64. Requires systemd user services and an X11 session. |

## Quick start

Server packages include the binaries and deployment scripts; Go, Node.js, and compilers are not required. Installers generate a host key and a long connection password for the `vncuser` account.

The Viewer is available in English and Simplified Chinese; the Windows server management window still uses Chinese labels, shown with English translations here.

### 1. Download

Download the package for your platform from [Releases](https://github.com/jumpserver/jumpvnc/releases/latest). The release’s `SHA256SUMS` file lists the SHA-256 checksum for each package.

| Component | Platform | Release asset |
| --- | --- | --- |
| Viewer | macOS (Apple Silicon) | `jumpvnc-viewer-macos-arm64.dmg` |
| Viewer | macOS (Intel) | `jumpvnc-viewer-macos-x64.dmg` |
| Viewer | Windows amd64 | `jumpvnc-viewer-windows-amd64-setup.exe` |
| Viewer | Linux amd64 / arm64 | `jumpvnc-viewer-linux-amd64.tar.gz` / `jumpvnc-viewer-linux-arm64.tar.gz` |
| Server | Linux amd64 / arm64 | `jumpvnc-server-linux-amd64.tar.gz` / `jumpvnc-server-linux-arm64.tar.gz` |
| Server | Windows amd64 | `jumpvnc-server-windows-amd64-setup.exe` |

### 2. Install the server

The server only needs TCP `5922` reachable from the Viewer by default. The internal VNC port `5900` stays on loopback.

#### Windows: run the installer

1. Run `jumpvnc-server-windows-amd64-setup.exe` and approve the elevation prompt. The installer prepares the Visual C++ runtime, initializes the configuration, registers the `JumpVNC` system service, and adds the firewall rule.
2. Open **JumpVNC Server → 设置 → JumpServer 接入** and copy the generated connection password. If **设置** is missing, right-click the tray icon, choose **以管理员身份管理** (Manage as administrator) and approve the Windows prompt.
3. On the JumpServer asset, enable **SVNC** (default port 5922). Add a **Password** account with username `vncuser`, paste the full password and grant this account to the intended users.
4. For a standalone Viewer, choose **SVNC**, enter the same address, port and connection password, and verify the SSH host fingerprint on first connection.

To rotate the password, change **高级设置 → 连接密码** on the Server, then update the JumpServer account and any standalone Viewer using it.

The `JumpVNC Server` service starts with Windows. Closing the management window, quitting the tray app, signing out, or switching users does not stop SSH or SFTP access. When the physical console session changes, the previous desktop connection ends and the server starts a capture process for the current console; reconnect in the Viewer to see the current sign-in screen or authorized desktop. Running the installer again upgrades in place and keeps the host identity. Upgrading the stock key-based setup creates a connection password for the new account configuration. Uninstalling removes the service and firewall rule but keeps user configuration and files.

#### Windows sign-in

The Viewer shares the current console. Upgrading unregisters the old JumpVNC Credential Provider and disables the dedicated local account created by JumpVNC. Its profile and files are kept.

#### Linux: run the installer script

Download the tar.gz for your architecture, then extract and install it from a terminal in a signed-in X11 desktop session (amd64 shown):

```bash
tar -xzf jumpvnc-server-linux-amd64.tar.gz
cd jumpvnc-server-linux-amd64
bash install.sh
```

The script runs as the current desktop user, requests sudo when needed, installs the program, prepares runtime libraries, generates keys and a password, and configures desktop login autostart. It prints the connection details and the private key path at the end. Re-run the script from a newer package to upgrade; existing configuration and credentials are kept. To install before a graphical session is available, run `bash install.sh --no-start`; the server starts at the next X11 login.

Server packages are built on Debian 13 for amd64 and arm64. Other distributions need a compatible glibc, FFmpeg, and X11 runtime. See the [Linux installation guide](docs/linux-install.md) for service management and configuration, and [headless deployment](deployments/linux/README.md) for Xvfb desktops.

### 3. Connect and transfer files

1. Open the Viewer. On macOS, open the DMG for your chip and drag JumpVNC into Applications. On Windows, run the setup program. On Linux, extract `jumpvnc-viewer-linux-<arch>.tar.gz` and run `sh install.sh` as a regular user, or install the included `.deb` or `.rpm`, then open JumpVNC from the application menu. Windows requires Microsoft Edge WebView2 Runtime; Linux requires GTK 3 and WebKitGTK. See [Viewer installation](client/README.md#安装) for package details.
2. Add an SVNC connection using the server address, port (default 5922), and username `vncuser`.
3. Verify the SSH host fingerprint and enter the full **connection password**. The Windows Server exposes it under **设置 → JumpServer 接入 → 复制连接密码**. On Linux the protected credential file is `connection-password.txt`.
4. On a locked Windows desktop, enter your Windows credentials on the remote sign-in screen.
5. After the desktop opens, click **File transfer** in the title bar to browse remote directories. Drag files from your computer into the panel to upload, or select a file and download it. File management requires SFTP to be enabled on the server.
6. Use **Settings** to switch between **Sharp** and **Video** modes. While the window is active, the text clipboard syncs in both directions automatically.

On the Windows console, right-click the JumpVNC tray icon and choose **远程连接** (Remote connections) to see source addresses and connection durations and to disconnect selected or all desktop sessions. For an installed service, only the elevated management window shows **设置** (Settings).

See the [Viewer guide](client/README.md) for more operations. For existing VNC viewers, see [SSH tunnel compatibility](docs/protocol.md#71-ssh-本地转发).

### Remote audio (Windows)

In a connected Viewer, open **Sound** in the title bar and select **Play remote audio**; use the slider to set the local volume. Both the server and Viewer must support audio. The server captures the current Windows default playback device. Turning playback off, disconnecting, or locking the screen stops audio for that connection. New connections start muted; no microphone or extra port is required.

## Documentation

The in-repo guides below are currently written in Chinese.

| Guide | Contents |
| --- | --- |
| [Viewer guide](client/README.md) | Installation, connection manager, `.svnc` files, file transfer, quality modes, and metrics. |
| [Linux server guide](docs/linux-install.md) | Installation, connection details, service management, and configuration. |
| [Headless Linux deployment](deployments/linux/README.md) | Xvfb desktops with Xfce or KDE Plasma. |
| [Development guide](docs/development.md) | Build, test, and backend entry points. |
| [SVNC specification](docs/protocol.md) | SSH subsystem, desktop and file authorization, compatibility, and the v0.1 draft. |
| [Connection file format](docs/connection-file.md) | `.svnc` v1 JSON format, import and export rules. |

## Build from source

The server requires Go 1.26.9 or later. The Viewer uses a separate Go module and requires Go 1.27.3 or later, Node.js, and npm.

```bash
go build -o bin/jumpvnc-server ./cmd/server

cd client
npm --prefix frontend ci
go tool mygo build -skip-dmg
```

See the [development guide](docs/development.md) for platform backends, tests, and packaging.

## Contributing

Issues and pull requests are welcome. For code changes, include tests and update the relevant guide under `docs/`.

## License

Copyright (c) 2014-2026 FIT2CLOUD, All rights reserved.

Licensed under the GNU General Public License version 3 (GPLv3), consistent with the [JumpServer main repository](https://github.com/jumpserver/jumpserver). See [LICENSE](LICENSE) for the full license text.

Third-party components retain their own licenses; see [third-party notices](THIRD_PARTY_NOTICES.md).
