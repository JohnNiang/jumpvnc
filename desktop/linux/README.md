# JumpVNC Server Linux 桌面后端（X11 / Wayland）

`svnc-desktop` 使用固定版本 LibVNCServer 0.9.15 提供 RFB 服务，运行时根据会话环境自动选择 X11 或 Wayland 后端：
- **X11 会话**：Xlib 读取当前 X11 桌面，XTEST 注入键鼠，XFIXES 获取光标和剪贴板变化。
- **Wayland 会话**：
  - 支持 `ext-image-copy-capture-v1` + `zwp-virtual-keyboard-v1` + `zwlr-virtual-pointer-v1` 的合成器（如 Hyprland / wlroots 系）：自动走原生 Wayland 后端（含独立光标捕获和 `ext-data-control-v1` 双向剪贴板），无需授权弹窗。
  - GNOME（Mutter）与 KDE Plasma 6（KWin）等合成器：自动走 `xdg-desktop-portal`（`RemoteDesktop` + `ScreenCast` + `Clipboard`）+ PipeWire 后端，支持 `persist_mode = 2` 持久保存 `restore_token`（保存在密码文件同级的私有状态目录，权限 `0600`），并支持通过 `SVNC_WAYLAND_BACKEND=portal|direct` 手动指定后端。

Go Agent 仍负责 SSH、公钥授权、审计、SFTP 和后端生命周期。

客户端视频模式优先协商 H.264（RFB 编码 50），沿用现有 SSH 桌面通道，无需额外端口。后端通过 FFmpeg 优先尝试 NVIDIA NVENC，再尝试当前用户可访问的 VAAPI render 节点；初始化失败、编码失败或编码器缓冲画面时，自动回退 `libx264` 软件编码。硬编运行失败时用当前画面重建软件 IDR，并通知客户端重置解码器。软件编码也失败时先发一个完整 Raw 矩形，再恢复普通 RFB 编码。

视频使用 Baseline、4:2:0、BT.709、无 B 帧，默认目标 6 Mbps / 30 fps。支持新版 Viewer 按连接协商平均码率和帧率，X11 最高 30 fps。只在画面变化或客户端请求刷新时编码，不累积历史画面队列。最多两个视频客户端；不支持视频的客户端、奇数分辨率或超过 4096×2160 的桌面继续使用 Tight/Raw 等协商编码。分辨率变化时重建编码器。X11 采集和 BGRA → YUV 转换仍在 CPU 上，没有实现 GPU 直接采集或零拷贝。

## 构建和部署

需要 C++17、CMake、pkg-config、FFmpeg 5.1+（libavcodec 59+，含 `libx264` 编码器）、JPEG/zlib、X11/XTEST/XFIXES 开发包，以及 Wayland 支持所需的 `wayland-client`、`wayland-scanner`、`xkbcommon`、`libpipewire-0.3` 和 `libsystemd`（可通过 `-DSVNC_ENABLE_WAYLAND=OFF` / `-DSVNC_ENABLE_PORTAL=OFF` 分别关闭）。LibVNCServer 使用固定提交源码构建并应用编码 50 钩子，不再链接系统 LibVNCServer。Debian 13 可安装：

```sh
sudo apt-get install ca-certificates git build-essential cmake pkg-config \
  libjpeg62-turbo-dev zlib1g-dev libavcodec-dev libavutil-dev libswscale-dev \
  libx11-dev libxtst-dev libxfixes-dev libwayland-dev libwayland-bin libxkbcommon-dev \
  libpipewire-0.3-dev libsystemd-dev
sh desktop/linux/prepare-sources.sh
cmake -S desktop/linux -B /tmp/svnc-linux-build -DCMAKE_BUILD_TYPE=Release
cmake --build /tmp/svnc-linux-build -j
sudo cmake --install /tmp/svnc-linux-build --prefix /opt/svnc
go build -o bin/jumpvnc-server ./cmd/server
```

以下步骤仅用于手动部署 `configs/linux.example.yaml` 的 SSH 公钥和独立 VNC 密码模式。使用发布包时请按[Linux 安装与管理](../../docs/linux-install.md)配置单密码接入。首次手动部署时保留已有 SSH 主机密钥。

```sh
umask 077
state=/var/lib/jumpvnc/$USER
sudo install -d -m 700 -o "$USER" "$state"
cp configs/linux.example.yaml "$state/config.yaml"
# 将配置中的 vnc.executable 设置为 /opt/svnc/backends/linux/svnc-desktop。
ssh-keygen -t ed25519 -N '' -f "$state/ssh_host_ed25519_key"
cp /path/to/client.pub "$state/authorized_keys"
# 在受保护的本地编辑器中写入独立的 VNC 密码，格式见下文。
"${EDITOR:-vi}" "$state/vnc-password.txt"
./bin/jumpvnc-server -config "$state/config.yaml"
```

后端密码文件是 1–8 字节可打印 ASCII 明文，可带一个结尾换行；与 TigerVNC 的 `vncpasswd` 文件不同。文件需为普通文件且组/其他用户无权限，后端拒绝符号链接。配置路径相对于 YAML 文件所在目录。SFTP 默认访问运行账户的 HOME，配置、凭据和后端程序须在 HOME 外；旧交换目录中的文件保留在原位置。

以已登录桌面的普通用户运行，继承当前图形会话环境（X11 的 `DISPLAY`/`XAUTHORITY`，或 Wayland 的 `WAYLAND_DISPLAY`/`XDG_SESSION_TYPE`/`XDG_RUNTIME_DIR`/`DBUS_SESSION_BUS_ADDRESS`）。可以沿用 [systemd 用户服务](../../deployments/jumpvnc.service)，从桌面终端导入环境后启动。仅监听 `127.0.0.1`，远程客户端仍通过 SSH 隧道接入，文件传输仅走专用 SFTP 目录。

LibVNCServer 静态链接。Debian 13 的基础运行库为 `libavcodec61 libavutil59 libswscale8 libjpeg62-turbo zlib1g libx11-6 libxtst6 libxfixes3`。只有 Wayland 会话才加载与 `svnc-desktop` 同目录、同版本的 `svnc-wayland.so`。默认模块包含原生和 Portal 两个后端，另需 `libwayland-client0 libxkbcommon0 libpipewire-0.3-0t64 libsystemd0`。仅部署 X11 时可同时关闭两个构建选项，省去模块和相应的开发包。

NVENC/VAAPI 另需相应 GPU 驱动及设备访问权限，程序不会修改权限。发布包附带固定版本 LibVNCServer 源码和许可证。离线构建可把该源码解压至 `desktop/linux/libvncserver`，或用 `SVNC_DEPENDENCIES` 指定包含该目录的路径。

## 范围和限制

- 共享默认 X screen 的整个根窗口；支持 TrueColor 像素格式。后端不自行创建虚拟桌面，也不提供显示器选择或登录界面。无显示器机器可由部署侧使用 [Xvfb + Xfce](../../deployments/linux/README.md) 提供桌面。
- 键鼠、垂直/水平滚轮、真实光标形状/位置；每个连接跟踪按键/按钮，断线释放其持有的输入。键盘使用当前 XKB 映射，未映射的 Unicode 字符需通过剪贴板粘贴。
- `view_only: true` 禁止键鼠和客户端剪贴板写入，SFTP 权限独立配置。
- 双向 UTF-8 文本剪贴板，兼容旧客户端 Latin-1。只共享 `CLIPBOARD`，不共享 `PRIMARY`、文件或图像。文本上限为 64 KiB，不支持 X11 INCR 大文本传输。
- 根窗口尺寸变化使用 NewFBSize 通知支持的客户端；不支持的客户端需重连。X 连接丢失会使后端退出，由 Agent/进程管理器恢复。
- 最多约每 33ms 全屏读取一次，64×64 分块比较后只标记变化区域。尚未采用 MIT-SHM/XDamage，也没有建立性能优势结论。
- **Wayland 支持范围**：已包含两套 Wayland 后端——原生协议后端（Hyprland / wlroots 系，已在 Omarchy 4.6 实机验收）与 `xdg-desktop-portal` + PipeWire 后端（GNOME / KDE Plasma 6，首次共享需在桌面确认授权并自动持久化 `restore_token`，已在 Fedora 45 的 GNOME Shell 51 / Mutter 与 KDE Plasma 6.8 / KWin 实机验收基础画面、光标、输入、剪贴板与 H.264 传输）。自动模式下，若原生 Wayland 后端因技术原因初始化失败会自动回退尝试一次 Portal；若用户主动停止共享或拒绝授权，则停止采集且不会自动恢复。Portal 运行在已登录用户会话中，不支持接管 GDM/SDDM 系统登录页。
- Portal 仅在关闭共享前已收到锁屏信号且有恢复令牌时，才会在解锁后自动恢复。若桌面先关闭共享再通知锁屏，解锁后请重新连接并授权。PipeWire 采集出错时，请在连接断开后重新连接。
- 原生后端收到停止信号后会保持停用，需手动重启服务。拔插显示器后，只有输出名称和已有的显示器信息都匹配时才会恢复采集。旧版合成器未提供输出名称时，确认显示器后请手动重启服务。若虚拟键盘或鼠标不可用，连接会降级为只读，禁止键鼠输入和写入桌面剪贴板。
- 尚需在目标发行版和实体桌面继续验收多屏热插拔、不同键盘布局、停止共享、锁屏/解锁及休眠恢复，并在 Debian 13 amd64/arm64 干净环境中验证安装包与 X11/Xvfb 兼容性。Xvfb 验收不等同于这些场景的实机验收。

后端使用 Linux parent-death signal 跟随 Agent 退出，也支持 SIGINT/SIGTERM。托管后端退出会导致 Agent 退出，避免保留失效的桌面入口。

## 验证

隔离环境安装 `ffmpeg xvfb xterm xdotool xauth xclip tigervnc-tools tigervnc-viewer openssh-client iproute2 xfonts-base`。以非 root 用户运行，确保测试端口 5922、5900、15900 空闲：

```sh
cmake --build /tmp/svnc-linux-build --target h264-smoke wayland-smoke
/tmp/svnc-linux-build/wayland-smoke
/tmp/svnc-linux-build/h264-smoke software
/tmp/svnc-linux-build/h264-smoke auto
go test -c -o /tmp/svnc-rfb.test ./tests/integration
SVNC_RFB_TEST_BINARY=/tmp/svnc-rfb.test SVNC_TEST_H264=1 \
  bash tests/integration/libvncserver.sh bin/jumpvnc-server /tmp/svnc-linux-build/svnc-desktop
SVNC_RFB_TEST_BINARY=/tmp/svnc-rfb.test SVNC_TEST_H264_ODD_GEOMETRY=1 \
  SVNC_TEST_DESKTOP_GEOMETRY=801x601x24 \
  bash tests/integration/libvncserver.sh bin/jumpvnc-server /tmp/svnc-linux-build/svnc-desktop
```

该测试使用临时 Xvfb 桌面和真实 TigerVNC Viewer，检查 SSH 白名单、VNC 认证、键鼠、中文文本剪贴板双向传输、SFTP、退出和 SSH 主机密钥持久化。可选编译 `go test -c -o /tmp/svnc-rfb.test ./tests/integration`，设置 `SVNC_RFB_TEST_BINARY=/tmp/svnc-rfb.test` 后运行上述脚本，额外检查错误密码、拒绝 None 认证、禁用 RFB 文件传输、不完整握手回收、Raw 画面、光标及 ExtendedClipboard 协商。

`h264-smoke` 使用合成画面验证 180 帧即时编码/解码、色彩通道和范围、分辨率变化与编码器重建；`auto` 同时验证无 GPU 环境的软件回退。协议测试检查编码协商、完整首帧、上下文重置、模式切换、双客户端上限、断线回收及实际 SSH/RFB 码流解码。奇数尺寸测试验证普通编码回退。在有 GPU 的真实 Linux 桌面上可运行 `h264-smoke hardware-fallback` 注入硬编故障，验收软件 IDR 回退；容器验证不代表 NVENC/VAAPI 驱动实测。编码器选择见 `h264.ready` 日志，运行统计见 `h264.stats`。FFmpeg 接口参考 [编码 API](https://ffmpeg.org/doxygen/7.0/group__lavc__encdec.html)。

2026-11-24 本地 Debian 13 arm64 和 amd64 隔离环境构建通过，两种架构分别验证 180 帧即时编解码（含 802×602 非宏块对齐尺寸）。arm64 的 Xvfb 实际 SSH/RFB 传输、H.264 解码、编码切换、客户端限制、断线回收、奇数尺寸回退、键鼠、剪贴板和 SFTP 均通过。amd64 在容器模拟环境运行；本轮没有真实 Linux GPU，不能据此确认硬编性能。

本目录代码采用 GPL-2.0-or-later。分发时附带 COPYING 并提供对应源码/构建脚本，依赖许可与源码要求按所用发行版/构建产物准备。
