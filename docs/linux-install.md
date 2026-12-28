# Linux 安装与管理

下载对应架构的 JumpVNC Server tar.gz，解压后在已登录的图形桌面（X11 或 Wayland）终端运行 `bash install.sh`。以当前桌面用户运行，脚本会按需请求 sudo 权限，不需要 Go、Node.js 或编译工具。

## 安装行为

- 程序安装到 `/opt/jumpvnc`，可在安装后删除下载包。
- 配置与凭据位于 `/var/lib/jumpvnc/<桌面用户名>`，位于 SFTP 文件根目录之外。目录权限为 `0700`，凭据文件权限为 `0600`。
- 首次安装生成 SSH 主机密钥和一个连接密码。SVNC 用户名固定为 `vncuser`，默认端口为 `5922`。文件根目录为安装时 Linux 桌面用户的主目录。
- 注册 `jumpvnc.service` 用户服务及桌面登录自启项，自动导入每次登录的图形会话环境（X11 / Wayland）；服务异常退出时自动重启。

## 系统要求

当前官方服务端包基于 Debian 13 构建，提供 amd64 和 arm64。需要 systemd 用户服务，支持 X11 与 Wayland（Hyprland / wlroots 原生协议及 GNOME / KDE Plasma 6 的 Portal + PipeWire；Portal 首次共享需在桌面确认授权）。缺少运行库时，安装脚本会在 Debian 13 上通过 apt 自动安装。其他发行版需要提供兼容的 glibc、FFmpeg 及图形运行库，脚本会在不兼容时停止，避免安装无法运行的程序。

安装包自带 `svnc-wayland.so`，仅在 Wayland 会话中加载。X11 和 `--no-start` 安装会跳过该模块的运行库检查。如果之后切换到 Wayland，请在该桌面重新运行下载包中的 `bash install.sh`，或提前安装模块所需的运行库。Debian 13 对应 `libwayland-client0 libxkbcommon0 libpipewire-0.3-0t64 libsystemd0`。GNOME 和 KDE 还需在用户会话中运行 PipeWire、xdg-desktop-portal 和对应的桌面门户服务。

在防火墙和安全组中按访问来源放行实际的 SVNC 端口（默认 TCP `5922`）。后端 VNC 仅监听回环地址，无需开放 `5900`。

暂时没有已登录的图形会话时，可运行 `bash install.sh --no-start`，安装后等待下次图形桌面登录自动启动。此模式不自行创建桌面；无显示器机器的独立桌面部署见 [Xvfb 说明](../deployments/linux/README.md)。

## 查看连接信息

安装结束时会列出服务器地址、端口、用户名和连接密码文件路径。要再次查看，请在被控机上以安装时的桌面用户执行以下命令。

```bash
bash /opt/jumpvnc/install.sh --info
```

如果有多个地址，选用 Viewer 或 JumpServer 能访问的地址。

单密码版本的 `--info` 只显示密码文件路径，默认为 `/var/lib/jumpvnc/<桌面用户名>/connection-password.txt`。在被控机上用文本编辑器打开该文件，复制完整的一行密码，保留首尾空格，去掉行尾换行。旧版安装脚本的输出可能包含密码，请勿将凭据贴入日志或工单。

首次使用独立 Viewer 连接前，在被控机上查看 SSH 主机公钥指纹。默认安装可执行以下命令。

```bash
ssh-keygen -E sha256 -lf "/var/lib/jumpvnc/$(id -un)/ssh_host_ed25519_key.pub"
```

## 连接桌面

- 使用 **独立 Viewer** 时，添加连接，协议选 **SVNC**，填写连接名称、服务器地址和端口。「高级设置 → SSH 用户名」保持 `vncuser`。点击「保存连接」，再双击保存的连接，按提示输入完整连接密码。首次连接时，将弹窗中的 `SHA256:` 指纹与上一步的输出逐字核对，一致后再信任。
- 使用 **JumpServer** 时，在资产上启用 **SVNC**，填写上述端口。添加一个「密码」类型的账号，用户名填 `vncuser`，密文填完整连接密码。将该账号授权给用户，用户从资产列表选择该账号连接。

## 升级与改密

以原桌面用户运行新包内的 `bash install.sh`。升级会保留 SSH 主机密钥。

- 如果已使用单密码，升级后继续使用原密码。
- 从旧版标准公钥配置升级时，安装程序先将原配置备份为同目录的 `config.yaml.before-password`，再迁移到单密码模式。按安装输出中的路径读取连接密码。
- 如果安装程序提示需检查自定义配置，先核对现有认证方式和桌面后端，保留原配置。

需要改密时，编辑 `--info` 指向的文件，写入一行新密码（至少 8 个字符，最多 1024 字节，不含控制字符），保持文件权限为 `0600`，再执行 `systemctl --user restart jumpvnc.service`。

迁移或改密后，在 JumpServer 资产中为 `vncuser` 配置新密码并核对账号授权。独立 Viewer 在「… → 编辑连接」中更新已保存的密码，未保存密码时下次连接输入新密码即可。改密不会改变主机指纹，指纹发生变化时请先向管理员核实。

## 服务与配置

```bash
systemctl --user status jumpvnc.service
systemctl --user restart jumpvnc.service
systemctl --user stop jumpvnc.service
journalctl --user -u jumpvnc.service -n 50
```

配置文件为 `/var/lib/jumpvnc/<桌面用户名>/config.yaml`，修改后重启服务生效。SFTP 的 `mode` 可设为 `read_write`、`read_only`、`write_only` 或 `disabled`，`root` 指定文件根目录。不要把配置、密钥、密码或程序所在目录设为 SFTP 根目录。

## 移除当前用户的自启

```bash
systemctl --user stop jumpvnc.service
rm "${XDG_CONFIG_HOME:-$HOME/.config}/autostart/jumpvnc.desktop"
rm "${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/jumpvnc.service"
systemctl --user daemon-reload
```

程序由系统安装，可能由多个桌面用户共用；上述步骤保留程序、配置、凭据及用户文件。
