<div align="center">
  <a href="https://github.com/jumpserver/jumpvnc"><img src="../docs/images/jumpvnc-icon.png" alt="JumpVNC" width="128" /></a>

# JumpVNC

**SSH + VNC，讓遠端桌面與檔案上傳下載共用一個安全連線。**

[![License](https://img.shields.io/github/license/jumpserver/jumpvnc?label=license)](../LICENSE)
[![Release](https://img.shields.io/github/v/release/jumpserver/jumpvnc?label=release)](https://github.com/jumpserver/jumpvnc/releases/latest)
[![Downloads](https://img.shields.io/github/downloads/jumpserver/jumpvnc/total?label=downloads)](https://github.com/jumpserver/jumpvnc/releases)

[English](../README.md) · [中文(简体)](README.zh-hans.md) · [中文(繁體)](README.zh-hant.md)

</div>

## 什麼是 JumpVNC？

JumpVNC 是 JumpServer 團隊開發的遠端桌面工具。VNC 提供桌面操作，SSH 提供身分驗證、加密與連線重用，SFTP 提供檔案上傳下載。在同一個 Viewer 視窗中即可操作遠端桌面、同步文字與傳輸檔案。

提供 macOS、Windows、Linux 用戶端，以及 Windows、Linux 伺服器。JumpVNC 是產品名稱，SVNC 是存取協定名稱，可獨立使用，無需部署 JumpServer。

JumpVNC 仍在早期開發階段，[SVNC 規範](../docs/protocol.md) 為 v0.1 草案，v1.0 之前可能調整。

## 介面截圖

<p align="center">
  <img src="../docs/images/connection-manager.png" alt="JumpVNC 連線管理" width="49%" />
  <img src="../docs/images/remote-desktop.png" alt="透過 JumpVNC 存取 Windows 桌面" width="49%" />
</p>

## 功能特點

| 特點 | 使用體驗 |
| --- | --- |
| **單一連接埠** | SSH 承載 VNC 桌面與 SFTP 檔案傳輸，預設只需開放 TCP `5922`。 |
| **檔案傳輸** | 在桌面視窗中瀏覽遠端目錄，從本機拖放上傳，或選取檔案下載，無需依賴 VNC 檔案傳輸擴充功能。 |
| **SSH 驗證** | 公開金鑰驗證、主機驗證與傳輸加密，桌面和檔案權限分別設定。 |
| **連線檔案** | 匯出和匯入 `.svnc` 連線檔案，檔案中不包含密碼、私密金鑰或主機信任狀態。 |
| **視訊編碼** | Windows 和 Linux 支援 H.264，優先使用硬體編碼，失敗時回退軟體編碼；文書辦公可切換清晰模式。 |
| **遠端聲音** | Windows 伺服器可將預設播放裝置的系統聲音傳送到 Viewer。 |

Linux 支援 X11 與 Wayland（Hyprland/wlroots 原生協定以及 GNOME/KDE Plasma 6 的 xdg-desktop-portal + PipeWire）。Windows 共用實體主控台桌面。多個連線存取同一個桌面。兩個平台均不支援選擇螢幕，Windows 另不支援旋轉螢幕；Linux 暫不支援音訊。

## 應用場景

- **遠端辦公與維運**：從 macOS、Windows 或 Linux 存取遠端桌面，操作業務軟體、排查問題，並在本機與遠端機器之間複製文字、上傳和下載檔案。
- **為 VNC 補上檔案傳輸**：遠端桌面操作時，直接將本機檔案上傳到遠端，或將遠端檔案下載到本機，無需再另外開啟檔案傳輸工具。
- **簡化網路存取**：桌面和檔案共用一個 TCP 連接埠，適合希望減少防火牆開放連接埠、使用 SSH 公開金鑰管理存取的環境。
- **無螢幕的 Linux 桌面**：搭配 Xvfb 提供遠端圖形環境，執行開發工具或圖形化管理程式。見 [無螢幕部署說明](../deployments/linux/README.md)。

## 平台支援

| 角色 | 平台 | 說明 |
| --- | --- | --- |
| 用戶端 | macOS | 提供 Apple Silicon 和 Intel 兩種架構的 DMG 安裝套件。 |
| 用戶端 | Windows | amd64，需要 Microsoft Edge WebView2 Runtime。 |
| 用戶端 | Linux | amd64 / arm64，需要 GTK 3 和 WebKitGTK。 |
| 伺服器 | Windows | x64，Windows 10 或更新版本，共用實體主控台桌面。 |
| 伺服器 | Linux | amd64 / arm64，需要 systemd 使用者服務和 X11 工作階段。 |

## 快速開始

下載套件已包含伺服器程式、桌面後端及部署指令碼，無需安裝 Go、Node.js 或編譯工具。安裝程式會自動產生連線認證資料，也可在安裝後改用既有 SSH 公開金鑰。

Viewer 介面支援 English 與簡體中文，尚未支援繁體中文；首次啟動跟隨系統語言，其他語言回退到簡體中文，可在連線管理頁右上角的設定選單切換語言，之後開啟的桌面分頁沿用該選擇。Windows 管理視窗目前仍為簡體中文介面，本文保留實際介面文字。

### 1. 下載

開啟 [GitHub Releases](https://github.com/jumpserver/jumpvnc/releases/latest)，下載對應平台的安裝套件。各安裝套件的 SHA-256 校驗值列在同一份 `SHA256SUMS` 中。

| 用途 | 平台 | 下載產物 |
| --- | --- | --- |
| 用戶端 | macOS（Apple Silicon） | `jumpvnc-viewer-macos-arm64.dmg` |
| 用戶端 | macOS（Intel） | `jumpvnc-viewer-macos-x64.dmg` |
| 用戶端 | Windows（amd64） | `jumpvnc-viewer-windows-amd64-setup.exe` |
| 用戶端 | Linux（amd64 / arm64） | `jumpvnc-viewer-linux-amd64.tar.gz` / `jumpvnc-viewer-linux-arm64.tar.gz` |
| 伺服器 | Linux（amd64 / arm64） | `jumpvnc-server-linux-amd64.tar.gz` / `jumpvnc-server-linux-arm64.tar.gz` |
| 伺服器 | Windows（amd64） | `jumpvnc-server-windows-amd64-setup.exe` |

### 2. 安裝伺服器

伺服器預設只需向用戶端開放 TCP `5922`，內部 VNC 連接埠 `5900` 保持回送監聽。

#### Windows：執行安裝程式

1. 執行 `jumpvnc-server-windows-amd64-setup.exe`，依提示授權安裝。安裝程式會準備 Visual C++ 執行階段、初始化設定、註冊 `JumpVNC` 系統服務，並新增防火牆規則。
2. 安裝完成後從開始功能表開啟 **JumpVNC Server** 管理視窗。主機金鑰、連線金鑰和 VNC 密碼均已自動產生，預設 SSH 使用者名稱為 `vncuser`，SSH 連接埠為 `5922`。檔案目錄預設為公用文件下的 `JumpVNC Files`。
3. 開啟「设置 → JumpServer 接入」，在 JumpServer 的**同一個 SVNC 資產上建立兩個帳號**。
   - **通道帳號**選「SSH 金鑰」，填入畫面顯示的 SSH 使用者名稱（預設 `vncuser`），點選「复制 SSH 私钥」填入私密金鑰。預設通道帳號保留為非特權帳號。
   - **桌面帳號**選「密碼」，名稱和使用者名稱可填 `vnc-desktop`，點選「复制 VNC 密码」填入密碼。將桌面帳號授權給使用者，連線時選擇此帳號。若變更了 SSH 使用者名稱，也需授權通道帳號。變更伺服器的 VNC 密碼後，同步更新桌面帳號的密碼。
4. 按一下「复制连接信息」取得位址、連接埠、使用者名稱、密碼和主機指紋；按一下「复制连接私钥」取得用戶端使用的 SSH 私密金鑰。

若視窗中沒有「设置」，請以滑鼠右鍵按一下系統匣圖示，選擇「以管理员身份管理」，通過 Windows 授權後即可開啟設定。

`JumpVNC Server` 服務隨系統啟動。關閉管理視窗、結束系統匣、登出或切換使用者後，服務繼續接受 SSH 和 SFTP 連線。切換實體主控台時，舊桌面連線結束，服務會為目前主控台啟動新的擷取程序；在 Viewer 中重新連線即可存取目前登入畫面或已授權的桌面。再次執行安裝程式可升級，保留既有設定與認證資料。解除安裝會移除服務和防火牆規則，保留使用者設定及檔案。

#### Windows 登入

Viewer 共用目前的主控台。升級安裝時會取消註冊舊版 JumpVNC 認證提供者，並停用由 JumpVNC 建立的專用本機帳號，保留其使用者設定與檔案。

#### Linux：執行安裝指令碼

下載對應架構的 tar.gz，在已登入的 X11 桌面終端機解壓縮並安裝（以下以 amd64 為例）：

```bash
tar -xzf jumpvnc-server-linux-amd64.tar.gz
cd jumpvnc-server-linux-amd64
bash install.sh
```

指令碼會以目前桌面使用者執行，視需要請求 sudo 權限，安裝程式、準備執行階段程式庫、產生金鑰和密碼，並設定桌面登入時自動啟動。安裝結束會顯示連線資訊和私密金鑰檔案位置；升級時重新執行新套件中的指令碼，原設定與認證資料會保留。暫時沒有已登入的圖形工作階段時，可執行 `bash install.sh --no-start`，安裝後等待下次 X11 桌面登入自動啟動。

目前下載套件基於 Debian 13 建置，支援 amd64 / arm64。其他發行版需要提供相容的 glibc、FFmpeg 及 X11 執行階段程式庫。服務管理與設定見 [Linux 安裝說明](../docs/linux-install.md)，無螢幕部署見 [Xvfb 說明](../deployments/linux/README.md)。

### 3. 連線桌面與傳輸檔案

1. macOS 開啟對應晶片的 DMG，將 JumpVNC 拖入「應用程式」；Windows 執行 Viewer 安裝程式；Linux 解壓縮後以一般使用者執行套件內的 `sh install.sh`，或使用套件內的 `.deb` / `.rpm` 安裝，再從應用程式選單開啟 JumpVNC。Windows 需要 Microsoft Edge WebView2 Runtime；Linux 需要 GTK 3 和 WebKitGTK，詳見 [用戶端安裝說明](../client/README.md#安装)。
2. 協定選擇 **SVNC**，填寫伺服器位址和連接埠（預設 `5922`）。「高级设置」中的 **SSH 用户名**（預設 `vncuser`）用於連線 JumpVNC 服務。如需指定私密金鑰，可從 Windows 管理視窗複製連線私密金鑰並儲存為本機檔案，或使用 Linux 安裝輸出指示的檔案，然後按一下「选择文件」。留空時使用本機 SSH 身分，加密私密金鑰需先加入 SSH agent。
3. 首次連線時核對伺服器的 SSH 主機指紋，並依提示輸入 **VNC 密碼**。Windows 伺服器可透過「复制连接信息」取得 VNC 密碼。Linux 伺服器的桌面密碼位於設定目錄中的 `vnc-password.txt`。
4. 連線到已鎖定的 Windows 桌面時，請在遠端登入畫面手動輸入 Windows 帳號憑證。
5. 進入桌面後，按一下標題列的「文件傳輸」瀏覽遠端目錄，從本機檔案管理員拖入檔案上傳，或選取檔案下載到本機。檔案管理需伺服器已啟用 SFTP。
6. 視需要在「设置」中切換清晰或視訊模式。目前視窗作用中時，文字剪貼簿會自動雙向同步。

在 Windows 實體桌面以滑鼠右鍵按一下 JumpVNC 系統匣圖示，選擇 **远程连接**，可查看來源位址、連線時間並中斷所選或全部桌面連線。安裝為系統服務後，只有以系統管理員身分開啟的視窗才會顯示「设置」。

更多操作見 [Viewer 使用說明](../client/README.md)。已有 VNC Viewer 的 SSH 通道接入方式見 [相容接入](../docs/protocol.md#71-ssh-本地转发)。

### 遠端聲音（Windows）

在已連線的 Viewer 頂部開啟「声音」，勾選「播放远端声音」，可用滑桿調節本機播放音量。需要伺服器和 Viewer 都支援聲音。伺服器會擷取目前 Windows 預設播放裝置的系統聲音；關閉播放、中斷連線或鎖定畫面會停止該連線的音訊。首次連線預設為靜音，無需開啟麥克風或額外連接埠。

## 文件

| 文件 | 內容 |
| --- | --- |
| [Viewer 使用說明](../client/README.md) | 安裝、連線管理、`.svnc` 檔案、檔案傳輸、畫質與效能指標。 |
| [Linux 安裝說明](../docs/linux-install.md) | 安裝、連線資訊、服務管理與設定。 |
| [無螢幕部署](../deployments/linux/README.md) | 使用 Xvfb 和 Xfce / KDE Plasma 提供桌面。 |
| [開發指南](../docs/development.md) | 原始碼建置、測試與後端入口。 |
| [SVNC 規範](../docs/protocol.md) | SSH 子系統、桌面與檔案授權、相容方式及 v0.1 草案。 |
| [連線檔案格式](../docs/connection-file.md) | `.svnc` v1 JSON 格式、匯入與匯出規則。 |

## 從原始碼建置

伺服器需要 Go 1.26.9 或更新版本。用戶端使用獨立的 Go 模組，需要 Go 1.27.3 或更新版本、Node.js 和 npm。

```bash
go build -o bin/jumpvnc-server ./cmd/server

cd client
npm --prefix frontend ci
go tool mygo build -skip-dmg
```

平台後端、測試與封裝方式見 [開發指南](../docs/development.md)。

## 參與貢獻

歡迎提交 Issue 和 Pull Request。程式碼變更請補充測試，並同步更新 `docs/` 下的相關文件。

## 許可證

Copyright (c) 2014-2026 FIT2CLOUD, All rights reserved.

本項目基於 GNU General Public License version 3（GPLv3）許可，與 [JumpServer 主倉庫](https://github.com/jumpserver/jumpserver) 一致。完整許可文本請參閱 [LICENSE](../LICENSE)。

第三方元件保留其各自許可，見 [第三方許可說明](../THIRD_PARTY_NOTICES.md)。
