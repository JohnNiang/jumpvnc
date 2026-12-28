import { getLocale, t } from './i18n.js';

export function isFileServiceDenied(error) {
  return (error?.message ?? error) === 'file-service-denied';
}

// The Go desktop process returns user-facing errors in Chinese. Keep the
// original messages stable at the bridge boundary and translate them here so
// the web UI can switch languages without changing the Go API.
const english = new Map(Object.entries({
  '剪贴板连接已过期': 'Clipboard connection expired.',
  '文件服务正在连接，请稍后再粘贴': 'Connecting to the file service. Try pasting again shortly.',
  '当前连接不允许粘贴文件': 'This connection does not allow pasting files.',
  '未获得粘贴授权，请使用文件传输上传': 'File paste permission is unavailable. Upload through File Transfer instead.',
  '无法读取本机文件，请重新复制': 'Cannot read the local file. Copy it again.',
  '只能粘贴普通文件，文件夹请使用「上传文件夹」': 'Only regular files can be pasted. Use “Upload folder” for folders.',
  '粘贴已失效，请重新复制文件': 'This selection has expired. Copy the files again.',
  '剪贴板文本超过 1 MiB': 'Clipboard text exceeds 1 MiB.',
  '剪贴板包含无效文本': 'Clipboard contains invalid text.',
  '远程路径无效': 'Invalid remote path.',
  '无权新建文件夹': 'You do not have permission to create folders.',
  '无权上传文件': 'You do not have permission to upload files.',
  '无权下载文件': 'You do not have permission to download files.',
  '无权访问此目录': 'You do not have permission to access this folder.',
  '文件名无效': 'Invalid file name.',
  '本地文件路径无效': 'Invalid local file path.',
  '请选择普通文件': 'Select a regular file.',
  '不支持传输符号链接或特殊文件': 'Symbolic links and special files cannot be transferred.',
  '目标位置已有同名文件或链接，无法创建文件夹': 'A file or link with this name already exists at the destination.',
  '所选文件或文件夹已更改，请重新选择': 'The selected file or folder has changed. Choose it again.',
  '远程目录已有同名文件': 'A file with the same name already exists in the remote folder.',
  '远程目录已有同名文件夹或特殊文件': 'A folder or special file with this name already exists in the remote folder.',
  '连接已更换': 'Connection changed.',
  '请填写 SSH 密码，或在连接设置中指定私钥': 'Enter the SSH password, or specify a private key in the connection settings.',
  '未找到本机身份，请选择私钥，或将私钥加入 SSH agent': 'No local identity found. Select a private key or add it to the SSH agent.',
  '服务器身份在确认后发生变化，请重新核对': 'The server identity changed after confirmation. Verify it again.',
  '已保存的密码只用于预配置的 g15 连接，请输入 VNC 密码': 'Saved passwords are only used for preconfigured g15 connections. Enter the VNC password.',
  '请填写文件路径': 'Enter a file path.',
  '请填写有效的 Agent 主机与用户名': 'Enter a valid Agent host and username.',
  '跳板机应为 SSH 主机名或别名': 'The jump host must be an SSH host name or alias.',
  'Windows 登录仅支持 SVNC 连接': 'Windows sign-in is only supported for SVNC connections.',
  'Windows 密码格式或长度无效': 'Invalid Windows password format or length.',
  '不支持的桌面连接方式': 'Unsupported desktop connection method.',
  '端口应在 1–65535 之间；SSH 隧道需要有效的 VNC 端口': 'Port must be between 1 and 65535; SSH tunneling requires a valid VNC port.',
  '请填写有效的服务器地址': 'Enter a valid server address.',
  '请填写 Windows 本机账号，例如 .\\Administrator': 'Enter a local Windows account, for example .\\Administrator.',
  '此平台暂不支持保存密码，可取消保存并在连接时输入': 'Saving passwords is not supported on this platform. Disable saving and enter the password when connecting.',
  '连接名称或地址包含无效内容': 'The connection name or address contains invalid content.',
  '连接必须指定 subsystem、vnc 或 forward': 'The connection must specify subsystem, vnc, or forward.',
  '连接字段与所选协议不匹配': 'Connection fields do not match the selected protocol.',
  '.svnc 文件必须是有效的 UTF-8 JSON，且不超过 1 MiB': 'The .svnc file must be valid UTF-8 JSON and no larger than 1 MiB.',
  '不支持此 .svnc 文件格式或版本': 'Unsupported .svnc file format or version.',
  '.svnc 文件应包含 1–1000 个连接': 'The .svnc file must contain 1–1000 connections.',
  '无效的 JumpServer 连接票据': 'Invalid JumpServer connection ticket.',
  '无效的 JumpServer 连接文件': 'Invalid JumpServer connection file.',
  '无法打开 JumpServer 连接文件': 'Unable to open the JumpServer connection file.',
  '无效的 NEC 主机公钥': 'Invalid NEC host key.',
  '连接文件已过期，请从 JumpServer 重新下载': 'This connection file expired. Download a new one from JumpServer.',
  '请选择 .svnc 连接文件': 'Select a .svnc connection file.',
  '.svnc 文件必须是最多 1 MiB 的普通文件': 'The .svnc file must be a regular file no larger than 1 MiB.',
  '未保存密码': 'No saved password.',
  '连接目标已更改，请先保存连接设置以记住 Windows 密码': 'The connection target changed. Save the connection settings before remembering the Windows password.',
  '连接已被删除': 'This connection was deleted.',
  '服务端拒绝 VNC subsystem；旧 Agent 可选择 VNC 协议并启用 SSH 隧道': 'The server rejected the VNC subsystem. For older Agents, select the VNC protocol and enable the SSH tunnel.',
  '服务端返回了未知的托管账号': 'The server returned an unknown managed account.',
  '原桌面连接已关闭': 'The original desktop connection is closed.',
  '无法确认 Windows 控制台状态': 'Unable to confirm the Windows console state.',
  '当前连接无可用的 Windows 登录请求，请重新连接': 'No Windows sign-in request is available for this connection. Reconnect and try again.',
  '这台服务端未提供 Windows 登录，请检查登录组件及桌面权限': 'This server does not provide Windows sign-in. Check the sign-in component and desktop permissions.',
  '当前控制台未就绪。若由其他用户占用，请检查该用户是否允许切换到此账号，以及 Windows 快速用户切换策略。': 'The console is not ready. If another user is using it, check whether that user allows switching to this account and the Windows fast user switching policy.',
  'Windows 登录未完成。请检查账号凭据、控制台用户的 JumpVNC 托盘和服务端 windows_login 日志。': 'Windows sign-in did not complete. Check the account credentials, the console user’s JumpVNC tray, and the server windows_login logs.',
  '桌面窗口已关闭': 'The desktop window is closed.',
  '当前窗口不是桌面连接': 'This window is not a desktop connection.',
  '未找到保存的密码，请重新填写': 'No saved password found. Enter it again.',
  '无法读取钥匙串中的密码，请确认登录钥匙串已解锁': 'Unable to read the password from Keychain. Make sure the login keychain is unlocked.',
  '钥匙串中的密码记录无效': 'The password record in Keychain is invalid.',
  '无效的密码记录标识': 'Invalid password record identifier.',
  '保存密码到钥匙串失败，请确认登录钥匙串已解锁': 'Failed to save the password to Keychain. Make sure the login keychain is unlocked.',
  '删除钥匙串中的密码失败': 'Failed to delete the password from Keychain.',
  '无法读取已保存的密码，请重新输入': 'Unable to read the saved password. Enter it again.',
  '密码长度超出 Windows 凭据管理器限制，请在连接时输入': 'The password exceeds the Windows Credential Manager size limit. Enter it when connecting.',
  'Windows 凭据管理器不可用，可暂不保存密码。': 'Windows Credential Manager is unavailable. You can continue without saving the password.',
  '跳板机地址不能包含密码': 'The jump host address must not contain a password.',
  'Go SSH 不执行 ProxyCommand，请将跳板机配置改为 ProxyJump': 'Go SSH does not support ProxyCommand. Change the jump host configuration to ProxyJump.',
  '跳板机端口应在 1–65535 之间': 'The jump host port must be between 1 and 65535.',
  '跳板机需要私钥或 SSH agent 身份': 'The jump host requires a private key or SSH agent identity.',
  '跳板机必须保存并校验主机身份': 'The jump host must save and verify the host identity.',
  '跳板机配置嵌套过深': 'Jump host configuration is nested too deeply.',
  '跳板机配置存在循环': 'Jump host configuration contains a cycle.',
  '最多支持 8 层跳板机': 'At most 8 jump host levels are supported.',
  '不支持此版本的连接配置': 'This version of the connection settings is not supported.',
  '连接配置包含无效或重复的分类': 'Connection settings contain invalid or duplicate categories.',
  '连接配置包含无效的服务器或分类': 'Connection settings contain invalid servers or categories.',
  '连接不存在': 'This connection no longer exists.',
  '连接名称应为 1–100 个字符': 'Connection names must be 1–100 characters.',
  '分类已被删除，请重新选择': 'The category was deleted. Select another one.',
  '分类已被删除': 'The category was deleted.',
  '分类名称应为 1–50 个字符': 'Category names must be 1–50 characters.',
  '已存在同名分类': 'A category with that name already exists.',
  '分类不存在': 'This category no longer exists.',
  '已有连接，请先断开': 'A connection already exists. Disconnect first.',
  'SSH 认证失败，请填写账号和密码': 'SSH authentication failed. Enter the account and password.',
  'Agent 已断开': 'Agent disconnected.',
  '该传输已失效，请重新选择文件': 'This transfer has expired. Select the files again.',
  '另一个传输正在进行': 'Another transfer is in progress.',
  '请选择要下载的文件': 'Select a file to download.',
  '文件传输不可用，桌面连接不受影响': 'File transfer is unavailable. The desktop connection is not affected.',
  '导出文件请使用 .svnc 扩展名': 'Use the .svnc extension for exported files.',
  '选择 SSH 私钥文件': 'Select SSH private key file',
  '选择上传文件': 'Select files to upload',
  '选择上传文件夹': 'Choose folders to upload',
  '保存远程文件': 'Save remote file',
  'JumpVNC · 连接管理': 'JumpVNC · Connections',
  '导入 JumpVNC 连接': 'Import JumpVNC connections',
  '导出 JumpVNC 连接': 'Export JumpVNC connection',
  'JumpVNC 连接': 'JumpVNC connection',
  '传输期间文件大小改变了（已传输 %d / %d 字节）': 'File size changed during transfer (%d / %d bytes transferred).',
  '已上传 %d 项，%s: %w': 'Uploaded %d items, %s: %w',
  '已下载 %d 项，%s: %w': 'Downloaded %d items, %s: %w',
  '第 %d 个连接: %w': 'Connection %d: %w',
  '请确认服务器身份：': 'Confirm server identity: ',
}));

const patterns = [
  [/^单个文件不能超过 (\d+ [KMGT]?B)，请重新选择文件$/, 'Each file must be $1 or smaller. Choose files again.'],
  [/^连接密码至少需要 (\d+) 个字符，最多 (\d+) 字节，且不能包含控制字符$/, 'The connection password must contain at least $1 characters, at most $2 bytes, and no control characters.'],
  [/^连接 VNC: ([\s\S]+)$/, 'Connect VNC: $1'],
  [/^打开本机 VNC 桥接: ([\s\S]+)$/, 'Open local VNC bridge: $1'],
  [/^打开桌面通道: ([\s\S]+)$/, 'Open desktop channel: $1'],
  [/^打开 VNC subsystem: ([\s\S]+)$/, 'Open VNC subsystem: $1'],
  [/^检查服务端托管账号: ([\s\S]+)$/, 'Check server managed account: $1'],
  [/^读取私钥: ([\s\S]+)$/, 'Read private key: $1'],
  [/^读取私钥失败；如使用加密私钥，请加入本机 SSH agent 并留空私钥字段: ([\s\S]+)$/, 'Failed to read the private key. If it is encrypted, add it to the local SSH agent and leave the key field empty: $1'],
  [/^读取本机 SSH agent: ([\s\S]+)$/, 'Read local SSH agent: $1'],
  [/^请确认服务器身份：([\s\S]+)$/, 'Confirm server identity: $1'],
  [/^读取服务器身份记录: ([\s\S]+)$/, 'Read server identity record: $1'],
  [/^服务器身份与本机记录不一致，请核对服务器指纹: ([\s\S]+)$/, 'Server identity does not match the local record. Verify the server fingerprint: $1'],
  [/^保存服务器身份: ([\s\S]+)$/, 'Save server identity: $1'],
  [/^读取 g15 VNC 密码: ([\s\S]+)$/, 'Read g15 VNC password: $1'],
  [/^连接 Agent: ([\s\S]+)$/, 'Connect to Agent: $1'],
  [/^Agent SSH 握手: ([\s\S]+)$/, 'Agent SSH handshake: $1'],
  [/^无效的 \.svnc 配置: ([\s\S]+)$/, 'Invalid .svnc configuration: $1'],
  [/^第 (\d+) 个连接: ([\s\S]+)$/, 'Connection $1: $2'],
  [/^传输期间文件大小改变了（已传输 (\d+) \/ (\d+) 字节）$/, 'File size changed during transfer ($1 / $2 bytes transferred).'],
  [/^清理未完成的上传文件失败: ([\s\S]+)$/, 'Failed to remove the incomplete upload: $1'],
  [/^清理未完成的下载文件失败: ([\s\S]+)$/, 'Failed to remove the incomplete download: $1'],
  [/^已上传 1 项，([\s\S]+?): ([\s\S]+)$/, 'Uploaded 1 item, $1: $2'],
  [/^已上传 (\d+) 项，([\s\S]+?): ([\s\S]+)$/, 'Uploaded $1 items, $2: $3'],
  [/^已下载 1 项，([\s\S]+?): ([\s\S]+)$/, 'Downloaded 1 item, $1: $2'],
  [/^已下载 (\d+) 项，([\s\S]+?): ([\s\S]+)$/, 'Downloaded $1 items, $2: $3'],
  [/^无效的跳板机: ([\s\S]+)$/, 'Invalid jump host: $1'],
  [/^读取跳板机 ([\s\S]+?) 的 ([\s\S]+?): ([\s\S]+)$/, 'Read $2 for jump host $1: $3'],
  [/^跳板机 ([\s\S]+?): ([\s\S]+)$/, 'Jump host $1: $2'],
  [/^连接跳板机 ([\s\S]+?): ([\s\S]+)$/, 'Connect to jump host $1: $2'],
  [/^跳板机转发: ([\s\S]+)$/, 'Jump host forwarding: $1'],
  [/^读取本机用户名: ([\s\S]+)$/, 'Read local username: $1'],
  [/^读取 SSH 配置: ([\s\S]+)$/, 'Read SSH configuration: $1'],
  [/^读取连接配置: ([\s\S]+)$/, 'Read connection settings: $1'],
  [/^连接配置损坏，未覆盖原文件: ([\s\S]+)$/, 'Connection settings are corrupted; the original file was not overwritten: $1'],
  [/^保存连接配置: ([\s\S]+)$/, 'Save connection settings: $1'],
];

function translateWrapped(text) {
  const direct = english.get(text);
  if (direct) return direct;
  for (const [pattern, replacement] of patterns) {
    const match = text.match(pattern);
    if (!match) continue;
    const inner = match[match.length - 1] || '';
    const translated = text.replace(pattern, replacement);
    if (!inner || inner === text || !translated.endsWith(inner)) return translated;
    return translated.slice(0, -inner.length) + translateWrapped(inner);
  }
  for (const [source, target] of english) {
    if (text.endsWith(source)) return text.slice(0, -source.length) + target;
  }
  return text;
}

export function localizeBackendMessage(message) {
  if (isFileServiceDenied(message)) return t('viewer.files.serviceDenied');
  const text = message == null ? '' : String(message);
  if (!text || getLocale() === 'zh-CN') return text;
  return translateWrapped(text);
}

export function localizeImportError(message) {
  // The import bridge prefixes errors with the original file name.
  const prefix = message.match(/^.*?\.svnc: /is)?.[0] || '';
  return prefix + localizeBackendMessage(message.slice(prefix.length));
}

export function errorText(error) {
  return localizeBackendMessage(error?.message || String(error));
}
