# JumpVNC 桌面客户端

JumpVNC 桌面客户端支持 macOS、Windows 和 Linux，可通过 [SVNC 接入协议](../docs/protocol.md) 或普通 VNC 连接远程桌面。

客户端使用 MyGo 窗口和 noVNC 画布。启动后直接显示连接列表。打开远程桌面后，窗口顶部显示「连接管理」和桌面标签。关闭最后一个桌面后，窗口回到连接列表并隐藏标签。Go 建立 SSH 连接，随后在同一连接中打开 `vnc` subsystem，并尝试打开 SFTP 会话；SFTP 被禁用或不可用时仍可使用桌面。应用仅给内置的 VNC 画布建立临时回环 WebSocket。支持 SFTP 的桌面会话会在顶部「工具」左侧显示「文件传输」，点击即可浏览远程文件；服务端默认以运行账户 HOME 为根目录。

## 安装

从 [GitHub Releases](https://github.com/jumpserver/jumpvnc/releases/latest) 下载对应平台的 Viewer 包。SSH、跳板机转发和 SFTP 均由 Go 实现，客户端不依赖本机 `ssh` 命令。

| 平台 | 安装方式 |
| --- | --- |
| macOS Apple Silicon / Intel | Apple Silicon 下载 `jumpvnc-viewer-macos-arm64.dmg`，Intel 下载 `jumpvnc-viewer-macos-x64.dmg`。打开 DMG，将 JumpVNC 拖入「应用程序」后启动。 |
| Windows amd64 | 运行 `jumpvnc-viewer-windows-amd64-setup.exe`，按当前用户安装并注册 `.svnc` 文件关联。需要 [Microsoft Edge WebView2 Runtime](https://developer.microsoft.com/microsoft-edge/webview2/)。 |
| Linux amd64 / arm64 | 解压 `jumpvnc-viewer-linux-<架构>.tar.gz`，以普通用户运行其中的 `sh install.sh`，安装到 `~/.local` 并注册应用菜单和 `.svnc` 文件关联；也可使用包内的 `.deb` 或 `.rpm`。 |

macOS 在 Finder 中将 JumpVNC 拖到 Applications 即可安装。许可证、第三方声明和对应源码位于应用包的 `Contents/Resources/Documentation/`。

Windows 安装程序的对应源码和依赖可在同版本 Linux Viewer 归档的 `sources/` 目录中获取。

Linux 使用系统 GTK 3 和 WebKitGTK。在 Debian / Ubuntu 上可用 `sudo apt-get install libgtk-3-0 libwebkit2gtk-4.1-0`（使用 t64 的发行版将 GTK 包名替换为 `libgtk-3-0t64`）；Fedora 使用 `sudo dnf install gtk3 webkit2gtk4.1`。`.deb` / `.rpm` 包声明这些运行依赖，由包管理器安装。用户安装方式可用 `sh install.sh --uninstall` 卸载。

密码保存目前仅支持 macOS 登录钥匙串。Windows / Linux 连接时输入密码，并取消“保存密码”；连接配置和私钥路径仍可保存。Windows 可直接指定未加密私钥；现有 SSH agent 支持使用 `SSH_AUTH_SOCK` 的 Unix socket，不支持 Windows OpenSSH agent 命名管道。

跳板机填写 `主机别名` 或 `[用户名@]主机[:端口]`，多级跳转以逗号分隔。客户端读取 `~/.ssh/config` 的 `Host`、`HostName`、`User`、`Port`、首个 `IdentityFile`、`UserKnownHostsFile`（单一路径）、`HostKeyAlias` 和 `ProxyJump`，支持配置中的 `Include`；不执行 `ProxyCommand`，不支持 `Match` 条件。首次连接分别确认跳板机与目标服务器的指纹，已保存的主机密钥不一致时拒绝连接。

## 构建

需要 Go 1.27.3 或更新版本、Node.js 和 npm。客户端使用独立的 Go 模块。

```bash
cd client
npm --prefix frontend ci
go tool mygo build -skip-dmg
```

应用图标源文件为 `resources/icon.png`，由 MyGo 构建为 macOS `.icns` 并写入应用包，供 Finder 和 Dock 显示。

在 Apple Silicon Mac 上，打开 `client/build/darwin-arm64/JumpVNC.app`。也可用 `go tool mygo build -platform darwin/universal -skip-dmg` 构建通用版本。

Windows 和 Linux 构建：

```bash
JUMPVNC_BUILD_OS=windows go tool mygo build -platform windows/amd64
go tool mygo build -platform linux/amd64,linux/arm64
```

Windows 产物位于 `build/windows-amd64/`，包括 `jumpvnc.exe` 和 NSIS 安装程序；Windows 构建机缺少 NSIS 时 MyGo 自动下载。跨平台只检查可执行文件可加 `-skip-installer`。Linux 产物位于 `build/linux-<架构>/`，包括应用归档、`install.sh`、`.deb`、`.rpm` 和 `PKGBUILD`。CI 在对应平台构建并打包源码、许可和 SHA-256 校验文件，Linux 还检查应用能否在 Xvfb 中打开窗口。

## 连接管理

管理窗口默认大小为 1180 × 780，首次打开使用列表视图，可切换为卡片视图。标题栏左侧按钮可折叠或展开侧栏，折叠状态会保留。左侧可在所有连接、收藏、自定义分类和未分类之间切换，也可按名称、地址、SSH 用户或跳板机搜索。标题栏右侧可以搜索，侧栏折叠时也可使用。连接列表标题旁的工具支持添加、导入、排序和切换视图。搜索快捷键为 macOS 的 `⌘K`，其他平台为 `Ctrl+K`。

界面支持简体中文和 English。首次启动根据系统语言选择，之后记住用户选择；在右上角「设置 → 通用」中切换语言后，管理页立即生效，新打开的桌面标签页沿用该设置。

- 侧栏左下角显示 JumpVNC 和当前版本号。
- 点击分类区域的 `+` 新建分类，进入分类后可重命名或删除。删除分类会将其中连接移到“未分类”。
- 添加和编辑连接时，协议选择位于最前面，支持 SVNC 和 VNC。SVNC 默认端口 5922，填写服务器地址、用户名 `vncuser` 和 Server 的连接密码。VNC 默认端口 5900，可直接连接；勾选「使用 SSH 隧道」后才显示 SSH 服务器、端口、用户名、跳板机和私钥。添加、编辑时可输入 VNC 密码并勾选保存；SSH 隧道也支持输入和保存 SSH 密码。已保存的密码不会回显，留空保留原密码，取消勾选会删除对应的保存密码。旧版 SSH 转发连接自动按 VNC + SSH 隧道展示。表单不使用折叠区。卡片的 `…` 菜单可编辑、移动分类或删除连接，星标按钮用于收藏。
- 单击条目选中，按住 Shift 点击可连续选择，⌘ 点击（Windows / Linux 用 Ctrl）可逐项加选或取消。卡片视图也支持按住鼠标左键拖框选择。右键点击选中的条目并选择“删除”，或按 Delete，确认后移除选中的本地连接配置。双击条目或单击“连接”会打开桌面标签页。再次打开同一条连接会切回已有标签。切换标签时，各桌面的 SSH、VNC 和 SFTP 会话保持连接。点击标签上的 × 关闭该连接，关闭整个窗口会结束所有连接。
- 连接与分类保存在 MyGo 用户数据目录的 `connections.json`，升级时沿用原有数据目录。配置写入采用原子替换，文件权限为 `0600`；损坏或未知版本的配置会显示错误并保留原文件。
- 密码保存到 macOS 登录钥匙串，连接配置只记录引用和保存状态。打开连接窗口后直接连接，背景只显示连接状态；缺少账号或密码时才弹出补填表单。补填弹窗提供「保存」和「连接」两个独立按钮：保存会更新该连接并写入钥匙串，显示成功后可继续连接或取消；仅连接时，补填内容只用于本次会话。已有 g15 连接继续兼容其本机凭据。新安装不自动创建测试连接。排序、视图和画质偏好单独保存在客户端本地存储中。

## .svnc 连接文件

从 JumpServer 下载的 `.svnc` 文件包含临时连接票据，请勿转发。双击后，JumpVNC 会通过 NEC 打开临时桌面，连接不会存入本地列表。票据默认只能使用一次，过期后需重新下载。

JumpVNC 导出的普通连接配置也使用 `.svnc` 扩展名，格式为 UTF-8 JSON，见 [文件格式规范](../docs/connection-file.md) 和 [示例文件](../configs/example.svnc)。双击后只导入配置，导入后由用户点击连接。也可点击管理页工具栏的“导入 JumpVNC 连接”按钮，单个连接通过卡片的“更多操作 → 导出 JumpVNC 连接”分享。

重复配置会跳过，同名但设置不同会新增，导入的连接归入“未分类”。文件不包含密码、私钥、本机路径、钥匙串引用或主机信任状态，导入不会覆盖已有连接的凭据。macOS 需使用重新构建的应用包以包含文件关联；系统默认打开程序未更新时，可通过“打开方式”选择 JumpVNC。

## 连接和传输

在桌面标签页的「设置 → 鼠标模式」中可以随时切换，下次连接沿用所选模式。默认的「智能鼠标」在普通桌面上由 Viewer 绘制光标。新版 Windows 后端报告指针已包含在画面里，或应用隐藏了系统指针时，Viewer 会收起本地光标。「使用被控端鼠标」让服务端把指针随画面发送，位置会体现网络延迟。「使用主控端鼠标」沿用 Viewer 收到的光标形状。第三方 VNC 服务的表现取决于其光标协商支持。

- 使用实际服务器 IP 或主机名连接端口 5922，通过 `vnc` subsystem 自动选择后端。服务端 SSH 入口需监听可达地址，例如 `0.0.0.0:5922`；后端 VNC 仍只监听回环地址。旧版保存的转发连接继续使用原有设置，端口不会自动迁移。
- 连接窗口平时不显示连接表单；只有需要补填时才弹出表单。未连接时可通过「连接设置」修改地址、协议等参数，表单内的「保存」只保存配置，不发起连接；取消会放弃本次修改。添加、编辑连接时仍按所选协议显示参数，VNC 密码不放入折叠区，不写入连接配置。SVNC 通过同一 SSH 会话使用桌面及 SFTP；普通 VNC 直连不提供 SFTP。SVNC 使用完整连接密码认证 SSH，并在本地派生桌面认证密码。首次连接未知服务器时，核对并确认界面显示的指纹，再保存到本机 `~/.ssh/known_hosts`。已有主机身份不一致时拒绝连接，不自动覆盖。不同跳板机上的回环地址自动使用独立的身份记录。已有 SVNC 连接升级后需填写新的连接密码。
- 右侧栏的「上传位置」显示服务器上的实际目录；Linux 默认如 `/home/svnc`，Windows 默认如 `C:\Users\Administrator`。进入子目录后，上传位置和拖放确认同步显示该目录。自定义目录按实际配置显示；旧 Agent 未提供路径时标注为服务端指定。
- 打开侧栏目录后，从 Finder 拖入普通文件，或点击「上传」。拖放后可核对文件名和目标目录，再开始上传。上传过程中可点击「取消上传」，停止当前文件和本批次后续文件，已完成的文件仍会保留。遇到同名文件时可选择「跳过」「保留两者」或「替换」。替换需要服务端支持，仅在上传成功后执行。
- 双击文件或勾选单个文件并点击「下载」，使用系统保存对话框选择位置。勾选多个文件或全选后，点击「下载」一次选择保存目录。批量下载和「保留两者」遇到同名文件时自动加编号，例如 `报告 (1).txt`。

前端包含 noVNC 1.7.0，构建会随应用附带其许可说明。

`native-rfb.js` 适配固定版本的 noVNC：LibVNCServer 0.9.15 仅声明 Provide 等剪贴板动作时，发送已协商的 UTF-8 Provide，避免中文退回 Latin-1；原生 WebView 在 mousedown 错报 `buttons=0` 时补全按下状态；根据键盘事件中的修饰键状态补全缺失的按下/释放事件。Mac 的 Command 映射为远端 Control，Option 映射为远端 Alt，启用自动同步时，粘贴前会先同步系统剪贴板。只读/未连接策略沿用 noVNC。

远端光标图像和点击热点随桌面显示比例一起缩放，窗口大小变化或展开侧栏时同步更新，避免模拟器等应用的自定义光标在缩小后的桌面上显得过大。Windows 后端在协商 VMware Alpha Cursor 扩展后发送完整 RGBA，保留模拟器原有样式、半透明边缘和阴影；旧服务端继续使用兼容光标格式。缩放时按预乘 Alpha 过滤颜色，避免黑边，Retina 使用高分辨率图像和 CSS `image-set`，显示尺寸与点击热点保持 CSS 坐标。原始光标保留用于重新缩放和详细指标。

## 画质与性能

客户端采用单层浅灰标题栏和桌面内容区，保留原生窗口按钮。左侧标签显示连接名，右侧「文件传输」可上传和下载文件，「工具」提供声音、剪贴板和设置。文件传输与设置按需从右侧展开，关闭后恢复完整桌面视图；Escape 可关闭当前侧面板。

连接管理页的「设置 → 远程桌面」可以设置默认画质和帧率上限。桌面工具中单独调整的画质和帧率会按连接保存，优先于全局默认值。首次使用时两项均为自动，从 6 Mbps / 30 fps 起步。持续出现编码、发送或渲染压力以及 SSH RTT 明显上升时降档，动态画面稳定后逐档提高。手动码率有标准 6 Mbps、高清 8 Mbps、超清 14 Mbps；帧率上限可选 15、30、60 fps。GDI 和 X11 采集最高 30 fps，Windows DXGI 支持请求 60 fps。实际更新率取决于画面变化、主机和网络。

文本优先适合小字和细线，使用普通 RFB 编码。已有清晰偏好沿用为文本优先。其他档位优先协商 H.264，兼容 Tight 等回退编码。网络状态中的 H.264 目标只展示后端确认的平均码率目标和帧率上限。旧服务端继续按自身设置编码。窗口缩放不改变传输分辨率。

点击已连接标签左侧的电脑图标，在图标下方查看该会话的网络状态、连接时长和桌面指标。「编码与采集」和「客户端渲染」默认展开，可分别收起。显示桌面统计的开关也在此处。

- **画面更新**：每秒完成且包含图像数据的 RFB 更新数，不代表抓屏 FPS 或显示器刷新率。元数据更新不计入，静止画面可以为 0。
- **桌面接收 / 累计接收**：只统计 VNC 通道的协议数据，不包含 SFTP、SSH 包头或加密开销。速率使用两次采样的实际时间差，首个样本显示采样中。
- **SSH RTT**：每 5 秒发送一次 SSH keepalive 请求得到的往返耗时，超过 15 秒的旧结果不显示。这不是键鼠输入到画面呈现的端到端延迟。
- **实际画面编码**：最近采样区间完成的数据块编码及数量，可以混用多个编码；空闲时显示最近的编码。
- **解码处理 / 块**：调用 noVNC 图像解码处理的平均同步耗时，分段到达的数据块合并计时；不包含浏览器异步 JPEG/PNG 或视频解码耗时。
- **绘制调用 / 次**：Canvas 画面复制调用的平均同步耗时，不代表 GPU 完成或屏幕已经呈现。
- **绘制队列等待 / 绘制队列**：等待 noVNC 绘制队列清空的平均时间，以及当前、峰值待处理操作数量。队列项不等同于视频帧。
- **未解析数据**：noVNC 接收缓冲区中未解析的字节，可能包含尚未完整到达的数据块，不能直接换算成延迟。

约每秒采样一次。断开、重连会清空上一连接的指标；连接中的画质切换保留累计流量。当前不测量服务端抓屏和编码耗时。性能适配依赖固定的 noVNC 1.7.0 内部方法，升级依赖时需运行前端测试并复验真实连接。

已搁置的虚拟屏原型文件不会编入当前应用。

```bash
npm --prefix frontend test
go test -race ./...
go vet ./...
```

## LibVNCServer 后端与文本剪贴板

正式 MyGo 客户端使用 noVNC 1.7.0 解码；LibVNCServer 用于 Windows 服务端。`client-libvnc` 是独立的 LibVNCClient/SDL 实验客户端，尚未替换正式客户端。“工具 → 设置 → 当前连接”显示 SVNC 入口（旧转发模式下同时显示后端 VNC 端口）与服务端上报的桌面名称，“网络状态 → 客户端渲染”显示客户端解码实现。

当前连接窗口激活时，文本剪贴板默认自动双向同步。可在连接管理页的「设置 → 远程桌面」关闭自动同步，此时通过「工具 → 剪贴板」手动发送或复制文本。本机复制后切回远程桌面即可粘贴；远端复制后可切回本机应用直接粘贴。后台连接不读取或改写系统剪贴板。客户端通过 MyGo 原生剪贴板 API 读取纯文本，每 250 ms 检查一次变化；相同文本与 CRLF/LF 换行差异不会重复发送，断开后停止同步。文件和图像不会作为空文本同步。

Mac 使用 ⌘C / ⌘V，Windows / Linux 使用 Ctrl+C / Ctrl+V；Konsole 等终端使用 Ctrl+Shift+C / V，Mac 对应 ⌘Shift+C / V。剪贴板窗口保留手动发送和复制到本机按钮，并显示同步状态或错误。发送只更新剪贴板，仍需在目标应用中执行粘贴。UTF-8 取决于服务端 ExtendedClipboard 支持；客户端文本上限为 1 MiB，原生 Linux 后端仍受其 64 KiB 上限约束。文件传输继续使用 SFTP。

2026-11-20，重建 macOS 客户端后，在 `alivnc · KDE Plasma 6` 实测通过：手动发送中文、多行、emoji；本机复制自动同步到 X11 `CLIPBOARD`；远端复制自动写入 Mac 系统剪贴板且可用 ⌘V 直接粘贴；⌘Shift+V 在 Konsole 粘贴中文。测试输入已清除，剪贴板恢复为测试前文本。Windows 后端本次未重新验收。

未获得 SFTP 会话时文件按钮禁用，桌面和剪贴板仍可使用。已有文件传输权限仍由 Agent 执行；客户端按钮状态不代表服务端完整的上传/下载授权。
