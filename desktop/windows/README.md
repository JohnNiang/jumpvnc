# JumpVNC Server Windows 桌面后端

日常部署请使用 [项目首页的双击安装方式](../../readmes/README.zh-hans.md#windows双击安装)。本页保留后端构建、手动部署和协议验收细节。

`svnc-desktop.exe` 使用 LibVNCServer 0.9.15、libjpeg-turbo 和 DXGI Desktop Duplication，共享当前登录用户的主屏。Go Agent 管理后端生命周期，并提供 SSH 转发、SFTP、授权和审计。文件传输只使用 SFTP；后端禁用 UltraVNC 文件传输，不编译 TightVNC 文件扩展。

支持客户端默认优先请求的 H.264 视频模式：RFB 编码 50（与 LibVNCServer 头文件中的 `rfbEncodingH264` 不是同一种封装），通过原 SSH 桌面通道传输。优先枚举 Media Foundation 硬件编码器，初始化或运行失败时转入软件编码。默认构建使用 Windows 内置的同步软件编码器。图像使用 NV12 / 4:2:0、Baseline、无 B 帧，默认目标 6 Mbps / 30 fps。新版 Viewer 可按连接协商平均码率和帧率，DXGI 最高 60 fps，GDI 最高 30 fps。请求码率和驱动回读不代表严格的输出上限，实际流量应单独采样。只在画面变化或客户端请求刷新时编码，最多两个视频客户端，支持正偶数尺寸且不超过 4096×2160；不满足条件时保留原 RFB 编码协商。软件编码也失败时先发送一个 Raw 矩形以保持已宣布的矩形数量一致，随后回退普通编码。

硬件 MFT 解锁异步接口后按 NeedInput / HaveOutput 事件处理，应用最多保留一幅在途画面；首帧事件等待上限为 1 秒，后续为 200 ms，超时回退软件。驱动 API 调用本身不受这些事件等待上限约束。失败后销毁硬件实例，用同一幅 NV12 图像重试软件 IDR，并通知 RFB 重置客户端解码上下文。格式协商后重新应用码率控制并记录可用的属性回读。采集回读和 BGRA → NV12 转换仍在 CPU 上，没有实现 DXGI 纹理直接送编码器。当前实机验证了 NVIDIA RTX 3060 Laptop GPU；其他厂商驱动需单独验收。

`h264.cmake` 为固定版本的 LibVNCServer 在构建目录生成编码协商/发送的覆盖源文件，不修改依赖检出；原源码钩子不匹配时构建失败。每个视频客户端独立维护编码上下文，重连、重新协商、尺寸改变或硬件回退时重建，并在新编码流首帧携带解码上下文重置标志。软件模式按变化区域的包围矩形编码，保留桌面像素尺寸。矩形的位置或尺寸改变时发送新的独立解码帧。硬件模式编码完整画面。`h264.config`、`h264.ready`、`h264.hardware_unavailable`、`h264.hardware_failed`、`h264.unavailable`、`h264.failed`、`h264.stats` 日志可用于排查编码器、码率和编码耗时；`hardware=1` 表示当前使用硬件 MFT，`hardware=0` 表示软件。

光标按连接协商。Viewer 使用主控端鼠标时，通过 VMware Cursor 伪编码 `0x574d5664` 接收独立的 RGBA 光标，保留热点、半透明边缘和阴影。使用被控端鼠标时，Viewer 取消请求光标形状，服务端将可见指针随桌面像素传输。DXGI 已经捕获指针时直接发送原画面。

智能鼠标同时请求可选的 `JVCS` 伪编码（`0x4a564353`）。零尺寸矩形后的一字节中，低四位表示抓屏方式（0 不可用、1 DXGI、2 GDI），高四位表示指针状态（0 未知、1 独立、2 已在画面中、3 隐藏）。后两种状态会收起 Viewer 的本地光标。仅请求旧 `JVCP` 扩展的客户端仍然只收到抓屏方式。

Windows 键盘通过 `SendInput` 的扫描码方式注入，包含退格、删除、导航键、修饰键和小键盘；主回车与小键盘回车分别跟踪，导航区和右侧修饰键保留 E0 标记。Pause 保留虚拟键回退，Unicode 文本仍走 Unicode 输入。避免只发送虚拟键码时，模拟器的键盘钩子收不到有效扫描码。`Ctrl+Alt+Del` 继续走系统服务的 SAS 通道。

## 构建

在 macOS/Linux 运行 `./prepare-sources.sh` 准备固定提交的依赖源码；Windows 也可以用 Git 按脚本中的提交准备 `libvncserver`、`jpeg`、`zlib` 三个目录。依赖与构建产物均不提交。

Windows x64 需要 Visual Studio 2022 C++ Build Tools、Windows SDK、CMake、NASM。在本目录运行：

```powershell
.\build.ps1
# CMake 不在 PATH 时：
.\build.ps1 -CMakeCommand 'C:\Program Files (x86)\Microsoft Visual Studio\2022\BuildTools\Common7\IDE\CommonExtensions\Microsoft\CMake\CMake\bin\cmake.exe'
```

可用 `-Dependencies C:\path\to\sources` 指向已准备的源码。输出为 `build\Release\svnc-desktop.exe`。构建使用动态 MSVC CRT，目标 Windows 需要匹配的 x64 Visual C++ 运行库。不要使用实验目录的旧二进制；正式后端有独立的命令行参数和权限控制。

测试 x264 软件编码时，从 VideoLAN x264 的固定提交 `31e19f92f00c7003fa115047ce50978bc98c3a0d` 构建带 x86 汇编优化的 Windows x64 静态库。使用与后端匹配的工具链，configure 参数为 `--enable-static --disable-cli --disable-opencl --bit-depth=8 --chroma-format=420`。将安装前缀传给 `.\build.ps1 -X264Root C:\path\to\x264`，交叉构建可传 `-DSVNC_X264_ROOT=<prefix>`。测试版在软件路径使用 `ultrafast` 和 `zerolatency`，启动日志显示 `encoder=x264-ultrafast hardware=0`；x264 初始化失败时仍可使用 Windows 内置编码器。分发测试二进制时请附上匹配的 x264 源码和 COPYING。对比两种编码器时，用 `Get-Process svnc-desktop | Select-Object PriorityClass` 核对两个进程的优先级，并保持 RDP 播放状态一致。

不操作当前桌面的光标/按键检查：

```powershell
cmake --build build --config Release --target input-smoke cursor-smoke
.\build\Release\input-smoke.exe
.\build\Release\cursor-smoke.exe
```

通过回环 SSH 隧道验证实际 Alpha 协商和回退：设置 `SVNC_RFB_ALPHA_ADDRESS`、`SVNC_RFB_PASSWORD_FILE`，运行 `go test ./tests/integration -run TestLibVNCAlphaCursor -v -count=1`。该检查只读，不移动鼠标、不注入按键、不改写剪贴板。

### 锁屏识别验证（Windows 10 / 11）

```powershell
cmake --build build --config Release --target lock-screen-smoke lock-screen-probe svnc-desktop-probe
.\build\Release\lock-screen-smoke.exe
.\build\Release\lock-screen-probe.exe
```

`lock-screen-smoke` 使用合成的会话和焦点状态。`lock-screen-probe` 在当前物理控制台观察 90 秒，只输出状态变化。从其他会话（例如 SSH 或 RDP）运行时，只查询物理控制台状态，跳过焦点检查并以退出码 2 结束。探针不请求提权、不读取输入值、不发送按键。测试目标不随服务安装。

要验证服务模式，在隔离的测试部署中将后端配置指向 `svnc-desktop-probe.exe`。保留现有服务启动方式，测试后端会在启动后 90 秒内通过独立线程观测，在桌面日志中记录 `lock.probe`。它仍提供原有的远程桌面功能。正式 `svnc-desktop.exe` 不包含探针。

以上命令使用 Visual Studio 的 Release 输出目录。在已获授权的测试控制台中依次核对已解锁、锁屏壁纸、PIN 输入、密码输入、切换用户和手动解锁。普通桌面启动的进程只适合测会话状态和访问限制。`input-desktop-unavailable` 表示无法访问输入桌面，`thread-not-winlogon` 表示检测线程不在登录桌面。只有与服务桌面后端处于相同的会话和安全桌面时，才有条件验证登录控件。

`pin-label` 和 `password-label` 仅表示受保护输入框的辅助功能标签匹配，不能确认选中的账户。未知标签记为 `protected-unknown`。两次采样的锁定状态或焦点不一致时，保留复查时的会话状态并将该次控件记为 `field=changed`。`password_seen` 和 `pin_seen` 单独报告是否见过稳定的标签，不要求完成整轮解锁。

`cycles` 统计从已解锁到锁定、再回到已解锁的完整次数。会话状态不明或中途注销会中断当前计数。`with_password_label` 和 `with_pin_label` 分别统计其中观察到密码和 PIN 标签的次数，同一轮重复采样只计一次。控制台切换或任一标签未覆盖时输出 `INCONCLUSIVE`（退出码 3）。只有密码选项时单独核对密码结果，PIN 记为未覆盖。`OBSERVED` 也需对照实际操作逐项确认，任何结果都不会触发自动输入。

## 配置与部署

Windows 安装程序默认创建使用单密码的系统服务。首次连接见[快速开始](../../readmes/README.zh-hans.md#快速开始)。手动部署使用的示例配置默认关闭 SFTP，启用时必须指定独立于服务账户 HOME 的文件目录，例如 `root: 'C:\Users\alice'`，并显式设置 `sftp.mode`。文件操作使用 Agent 的服务账户权限，由 `os.Root` 限定在配置的目录内；系统服务不自动跟随当前登录用户切换文件根目录。Agent 配置、主机私钥、凭据和桌面后端需放在 SFTP 根目录之外，例如 `C:\ProgramData\SVNC`。右侧文件栏显示实际上传位置，进入子目录后上传到当前目录。

在仓库根目录构建 Agent：

```powershell
go build -o bin\jumpvnc-server.exe .\cmd\server
```

以下示例仅用于手动部署 SSH 公钥和独立 VNC 密码的兼容模式。以存放配置文件的目录为基准，将后端放到 `backends\windows\svnc-desktop.exe`。复制 `configs/windows.example.yaml`，准备 SSH 主机密钥、公钥授权文件和 `vnc-password.txt`。密码文件是 **1–8 字节可打印 ASCII 明文**，允许结尾一个 LF/CRLF，不是 TigerVNC/UltraVNC 的加密密码文件。密码不传入命令行，也不写入日志。用 NTFS ACL 限定运行账户和 SYSTEM/管理员读取配置、密钥及密码；交换目录不要包含这些文件。

```yaml
vnc:
  engine: libvncserver
  listen: "127.0.0.1:5900"
  executable: backends/windows/svnc-desktop.exe
  password_file: vnc-password.txt
  view_only: false
```

### 托盘控制

用户登录后自动显示 `JumpVNC Server` 托盘。双击图标可查看服务状态。当前控制台用户还可以查看和断开远程桌面连接。安装为系统服务时，普通窗口不显示「设置」。右键点击托盘图标，选择「以管理员身份管理」并通过 Windows UAC 授权后，才能管理服务和修改配置。

标准安装在「设置 → JumpServer 接入」显示地址、端口和用户名。点击「复制连接密码」获取独立 Viewer 或 JumpServer 密码账号使用的完整密码。「设置 → 高级设置 → SSH 连接」显示主机密钥指纹。文件根目录和访问权限在「设置 → 文件传输」中配置。

在「设置 → 高级设置 → 连接密码」中可以查看当前密码。新密码至少 8 个字符，点击「保存并应用」后服务会重启。同步更新 JumpServer 资产的 `vncuser` 账号密码和独立 Viewer 已保存的连接密码。

关闭管理窗口只隐藏窗口，退出托盘或注销用户不会停止后台服务。停止服务会断开桌面和 SFTP 会话。

### Windows 系统服务

服务模式由 Windows 服务控制管理器开机启动。Agent 在 Session 0 运行，`svnc-desktop.exe` 在 Windows 控制台会话里跟随当前输入桌面。服务模式使用 DXGI 抓屏，可在 DXGI 初始化失败、抓屏中断或没有首帧时回退到 Windows GDI。两种抓屏方式都依赖 Windows 提供可捕获的控制台画面。

Windows 服务名和显示名均为 `JumpVNC`，默认安装目录为 `%ProgramFiles%\JumpVNC`。

安装脚本默认同时配置登录后自动显示托盘，以及开始菜单中的 **JumpVNC Server** 入口。托盘读取系统服务的实际状态，可启动、停止、重启服务、修改连接密码、编辑 `service.yaml` 和查看服务日志；关闭管理窗口只隐藏窗口，退出托盘或注销用户不会停止后台系统服务。直接修改配置文件后需重启服务。普通用户可以查看服务状态；点击「以管理员身份管理」经 Windows UAC 授权后进行控制和配置。标准安装默认允许读写公用文档下的 `JumpVNC Files`。手动部署的服务模式示例默认关闭 SFTP，设置访问模式及明确的文件根目录后可启用。普通 VNC 入口保持关闭。

已有服务可以单独安装托盘登录入口：

```powershell
.\deployments\windows\install-service-tray.ps1 -Agent .\bin\jumpvnc-server.exe
# 立即打开管理窗口：
.\bin\jumpvnc-server.exe -manage-service -open-panel
```

托盘总是使用 Windows 服务注册的配置路径，`-config` 不会更改它管理的文件。同一用户、同一桌面和权限级别只保留一个管理托盘，重复打开管理窗口会激活已有窗口。安装时加 `-NoTray` 可只安装后台服务。


用管理员权限把发布包解压到 `%ProgramFiles%\JumpVNC`。将 [服务模式示例](../../configs/windows.service.example.yaml) 复制为部署目录下的 `service.yaml`，并准备 SSH 主机密钥和 `connection-password.txt`。用户名为 `vncuser`，无需单独设置 VNC 密码。服务以 `LocalSystem` 运行，限制部署目录、配置引用的可执行文件及密钥文件的 ACL，只允许管理员和 SYSTEM 修改。服务模式要求使用 SSH/SVNC 和 `libvncserver` 后端，并关闭普通 VNC 兼容入口。SFTP 可按需配置，启用时不接受服务账户 HOME 作为文件根目录，原有目录隔离、凭据排除和访问模式限制继续生效。回环后端只接受来自 Agent 进程的连接。若已有托盘或计划任务占用同一端口，先停止相应实例。

在部署目录打开管理员 PowerShell：

```powershell
.\deployments\windows\install.ps1 -Agent .\bin\jumpvnc-server.exe -Config .\service.yaml -Start
Get-Service JumpVNC
```

用 SVNC 连接。Windows 停留在登录或锁屏界面时，在原生界面输入 Windows 凭据。若目标要求 `Ctrl+Alt+Del`，将鼠标移到 Viewer 的悬浮「工具」按钮上，点击快捷栏中的「Ctrl+Alt+Del」，并在 Windows 组策略的「Windows 登录选项」里允许服务发送软件安全注意序列。服务通过 Windows `SendSAS` API 请求该操作，由 Windows 执行组策略。Agent 和抓屏日志分别写入 `service.yaml.service.log` 与 `service.yaml.desktop.log`。

在目标机断开物理显示器并冷启动，全程不连接 RDP，依次验证登录界面、登录、锁屏与解锁、注销后的重新登录。还需验证崩溃重启与手动停止服务后端口回收。

### 独立版 Windows 解锁

需要配套更新 Viewer、Go Agent 和 `svnc-desktop.exe`。只支持已有本地账号登录的物理控制台，首次登录和注销后登录仍由用户完成。使用方式见 [Viewer Windows 解锁](../../client/README.md#windows-解锁)。

系统服务核对活动会话、账号 SID 和桌面后端进程。唤醒锁屏后，如果仍在 LogonUI 且没有聚焦的受保护输入框，后端会通过系统服务请求一次 `Ctrl+Alt+Del`，由 Windows 按组策略处理。已有密码框或 PIN 框时跳过这一步。

后端在 Winlogon 桌面复核 LogonUI 的账号、焦点和密码控件，仅通过该控件提交密码。遇到 PIN、未知控件、未出现密码框或控件拒绝写入时，交由用户手动操作。此功能不依赖 Credential Provider。系统确认成功解锁后，才记录本次连接与登录会话的对应关系。

实机验收需核对手动解锁、连接时自动解锁、主动断开回锁和取消设置。另测 PIN、不同账号、多人连接、手动重新锁屏、断网重连和旧服务。只读探针的结果仅用于判断控件识别情况。

开发调试需要以当前用户运行时，可显式使用 `deployments/windows/install-interactive.ps1` 注册交互任务。

## 支持范围

- 仅 IPv4 回环监听，SSH 承担远程传输加密。标准安装从连接密码派生桌面凭据，公钥模式可单独配置 VNC 密码。
- 主屏画面、普通键鼠、滚轮；每个连接独立跟踪按键状态，断线释放该连接持有的按键。
- `view_only: true` 在服务端拒绝键鼠和客户端剪贴板写入，仍可查看画面和接收文本剪贴板。SFTP 的上传/下载权限通过 `sftp.mode` 单独配置。
- 双向文本剪贴板：ExtendedClipboard 支持 UTF-8，旧客户端使用 Latin-1 回退；不传文件、HTML 或图像。JumpVNC 客户端在当前桌面窗口激活时自动双向同步系统文本剪贴板，也可通过“剪贴板”窗口手动发送或复制文本。
- Windows 光标形状、热点、隐藏状态和位置通过 RFB 传输。半透明边缘与老式反色光标使用掩码近似，尚未覆盖所有自定义/动画光标。
- DXGI 访问丢失后保留连接并清空旧画面，重试普通桌面抓屏。主屏分辨率变化通过 NewFBSize 通知支持的客户端，不支持的客户端需要重连。

Viewer 开启“播放远端声音”后，Windows 后端通过 WASAPI 采集当前会话默认播放设备的声音。尚不支持多屏选择、旋转屏、虚拟屏或 Windows 用户会话隔离。登录界面和安全桌面使用系统服务模式。锁屏、休眠和分辨率变化仍需在目标设备做实机验收。

抓屏最多约每 16ms 尝试一次，实际吞吐受画面变化、客户端请求、编码和网络影响。当前保持单线程持有 LibVNCServer 与帧缓冲，避免并发修改造成画面撕裂；尚未进行线程拆分和 DXGI dirty/move regions 优化，不宣称相比 UltraVNC 更快。

## 许可与依赖

本目录代码与 LibVNCServer 使用 GPL-2.0-or-later。发布二进制时附带 COPYING，以及按许可证提供的对应源码和构建脚本；libjpeg-turbo、zlib 的许可文件也应随包提供。`cmake --install build --config Release --prefix C:/package` 可安装后端和 GPL 许可，完整分发仍需准备依赖许可及对应源码。

## 验证入口

仓库根目录运行 `go test -race ./...` 和 `go vet ./...`，客户端模块分别运行相同命令，并执行前端测试与 MyGo 构建。

在本机建立到测试后端的 SSH 隧道后，可显式运行真实 RFB 验收；正常单元测试不会访问远端桌面：

```sh
SVNC_RFB_ADDRESS=127.0.0.1:15905 \
SVNC_RFB_PASSWORD_FILE=/private/path/vnc-password.txt \
go test ./tests/integration -run TestLibVNCBackend -v -count=1
```

该验收验证认证、无认证请求拒绝、禁用 RFB 文件传输、不完整握手回收、分包协商、Raw 画面、光标与 ExtendedClipboard 能力。真实键鼠、中文剪贴板双向同步及只读策略需要在独立临时测试窗口验收，避免向其他应用发送测试输入。LibVNCServer 0.9.15 的剪贴板广播 API 不过滤未认证客户端，本适配层在认证完成前延迟广播，并在 10 秒后回收未完成的握手。

## 2026-11-24 H.264 试用验收

同日修复系统服务文件管理：原服务模式强制关闭 SFTP，导致客户端文件管理不可用。服务现在允许显式配置的 SFTP 根目录，同时拒绝服务账户 HOME、保留普通 VNC 兼容入口禁用及原有目录/凭据隔离策略。g15 恢复 `read_write`，根目录为 `C:\Users\Administrator`；实际目录浏览、上传、下载、内容比较、重命名和清理均通过，客户端文件管理已恢复，盘符越界请求被拒绝。Windows 原生服务策略及配置 ACL 测试通过。原 Agent 和配置备份在 `C:\Program Files\SuperVNC\backups\before-sftp-restore-20261124-144704`，H.264 桌面后端未替换。

硬件编码补充：

- g15 默认选择 `NVIDIA H.264 Encoder MFT`，实际桌面会话的 `h264.ready` / `h264.stats` 均确认 `hardware=1`，同时观察到 NVIDIA 编码引擎有负载。客户端画面正常，采样约 4–5 Mbps、每秒约 23–25 次画面更新，绘制队列与未解析数据为 0。与此前软件编码观察的画面内容不同，不作为严格性能对比。
- 同一 2560×1440 合成任务、120 帧：软件每帧进程 CPU 时间约 36 ms，硬件多次采样约 10–13 ms（包含合成图像更新和色彩转换）。短流媒体速率软件约 6.09 Mbps、硬件约 8.08 Mbps，说明 6 Mbps 的请求和回读不是实际输出硬上限；没有为了达到码率目标丢弃已编码的参考帧。
- 严格硬件模式全程 120 帧均未回退；在第 60 帧已经提交硬件后注入故障，自动软件重试成功，编码流代次增加，重试帧包含 SPS/PPS/IDR，合计仍输出 120 帧。FFmpeg 解码和 noVNC 访问单元解析均为 120 帧。故障注入只编入 `h264-smoke`，不编入正式后端。
- 硬件临时后端的真实 RFB 验收通过：首帧、后续帧、两轮 H.264 → Raw → H.264 切换，以及原有认证拒绝和 Raw/光标/剪贴板协商。
- 升级前的软件编码后端及 `restore.ps1` 保存在 g15 的 `C:\Program Files\SuperVNC\backups\before-hardware-h264-20261124-130134`。

最初的软件编码试用记录：

- Windows 后端交叉构建、macOS Universal 客户端构建通过。
- g15 软件编码合成验收：2560×1440 桌面中一个 960×540 区域持续变化，120 帧全部输出，媒体平均约 6.09 Mbps。FFmpeg 完整解码 120 帧通过；客户端访问单元解析也得到 120 帧（含两个关键帧）。此数据不是游戏性能对比。
- 真实回环 SSH 隧道验收通过：编码 50 首帧的 SPS/PPS/IDR、后续帧、两轮 H.264 → Raw → H.264 切换；原有认证拒绝、文件扩展拒绝、未完成握手回收、Raw/光标/剪贴板能力验收通过。
- Mac MyGo / noVNC 真实显示了 g15 的游戏窗口：当时均衡档接收约 27–34 Mbps，视频档约 5–6 Mbps、每秒约 24 次画面更新，采样时绘制队列和未解析数据均为 0。动态画面没有严格重放，这只是同一会话的观察，不能视为通用性能保证；未测量输入到显示的延迟。
- g15 只替换已安装的 Windows 后端，原文件和 `restore.ps1` 保存在 `C:\Program Files\SuperVNC\backups\before-h264-20261124-123253`。SSH 入口和凭据沿用原部署。

合成编码测试不采集桌面：

```powershell
cmake --build desktop/windows/build --config Release --target h264-smoke
.\desktop\windows\build\Release\h264-smoke.exe "$env:TEMP\svnc-h264-smoke.h264"
# 强制软件、严格硬件验收、模拟硬件在途故障：
.\desktop\windows\build\Release\h264-smoke.exe "$env:TEMP\svnc-software.h264" software
.\desktop\windows\build\Release\h264-smoke.exe "$env:TEMP\svnc-hardware.h264" hardware
.\desktop\windows\build\Release\h264-smoke.exe "$env:TEMP\svnc-fallback.h264" fallback
```

真实协议验收显式指定临时后端的 SSH 回环隧道：

```bash
SVNC_RFB_H264_ADDRESS=127.0.0.1:15906 \
SVNC_RFB_PASSWORD_FILE=/private/path/vnc-password.txt \
go test ./tests/integration -run TestLibVNCH264Backend -v -count=1
```

## 2026-11-19 g15 接入验收

Windows x64 Release 构建与 Go Agent 交叉构建通过。独立试用入口为 Agent `127.0.0.1:2225`、VNC `127.0.0.1:5905`；手动交互任务 `svnc-libvnc-managed-check`，没有登录自启触发器。连接客户端时使用 SSH 跳板 `g15`，VNC 目标仍填回环地址和测试端口，凭据沿用原部署。

已验证：

- 正常 VNC 认证，错误密码和未声明的 None 认证被拒绝。
- Raw 与 Tight/JPEG 画面、真实光标及 ExtendedClipboard 能力协商；分两段发送 SetEncodings 后正常读取画面。
- 临时窗口实际收到一次点击和一次 F8；独立只读实例发送相同事件未增加计数，也不能改写剪贴板。
- 中文文本经 ExtendedClipboard 双向传输；剪贴板变化期间，未完成握手的连接收不到剪贴板数据；不完整握手约 10 秒被回收。
- RFB 文件传输入口拒绝；同一 Agent 的 SFTP 可上传、下载、比较并删除测试文件。
- 后端被终止后 Agent 停止监听；手动重启恢复。停止计划任务后 Agent 和桌面后端均退出。
- Go 与客户端 race 测试、vet、前端测试、前端打包和 macOS MyGo app 构建通过；Agent 日志仍为逐行 JSON。

临时测试窗口、只读测试任务和测试文件已清理。此次为功能验收，没有建立相同画质下相对 UltraVNC 的性能优势结论。

2026-11-20，g15 的托管试用入口已迁到 `C:\ProgramData\SVNC\managed`，SFTP 根目录改为 `C:\Users\Administrator`。SSH 主机密钥及 VNC 密码已重新生成并同步到本机专用连接配置。原目录中的上传文件保留。

2026-11-20，g15 托管实例已更新为支持 VNC subsystem 的 Agent，SSH/SVNC 入口迁到 `127.0.0.1:5922`，后端仍为 `127.0.0.1:5905`。同一入口保留 SFTP 与受目标白名单限制的 `direct-tcpip`；普通 VNC 兼容入口保持关闭。任务仍为 `svnc-libvnc-managed-check`，当前用户交互运行，没有新增登录自启。

本机 g15 连接已迁为 SVNC subsystem 并重建客户端，实机已显示 2560×1440 桌面。通过 subsystem 和旧转发分别完成 RFB 认证拒绝、Raw 画面、光标、ExtendedClipboard 能力和未完成握手回收验收，SFTP 上传/下载内容一致并清理测试文件。此次没有操作远端键鼠或改写剪贴板。部署前程序、配置与任务 XML 备份在 `C:\ProgramData\SVNC\managed\backups\before-svnc-5922-20261120-103527`；主机密钥与 VNC 密码沿用原配置。
