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
| **SSH 驗證** | 使用一組連線密碼存取遠端桌面和檔案。SSH 驗證主機身分並加密傳輸，桌面和檔案權限分別設定。 |
| **連線檔案** | 匯出和匯入 `.svnc` 連線檔案，檔案中不包含密碼、私密金鑰或主機信任狀態。 |
| **視訊編碼** | Windows 和 Linux 支援 H.264，優先使用硬體編碼，失敗時回退軟體編碼；文書辦公可切換清晰模式。 |
| **遠端聲音** | Windows 伺服器可將預設播放裝置的系統聲音傳送到 Viewer。 |

Linux 支援 X11 與 Wayland（Hyprland/wlroots 原生協定以及 GNOME/KDE Plasma 6 的 xdg-desktop-portal + PipeWire）。Windows 共用實體主控台桌面。多個連線存取同一個桌面。兩個平台均不支援選擇螢幕，Windows 另不支援旋轉螢幕；Linux 暫不支援音訊。

## 應用場景

- **遠端辦公與維運**：從 macOS、Windows 或 Linux 存取遠端桌面，操作業務軟體、排查問題，並在本機與遠端機器之間複製文字、上傳和下載檔案。
- **為 VNC 補上檔案傳輸**：遠端桌面操作時，直接將本機檔案上傳到遠端，或將遠端檔案下載到本機，無需再另外開啟檔案傳輸工具。
- 桌面和檔案傳輸**共用一個連接埠**，方便依存取來源設定防火牆。
- **無螢幕的 Linux 桌面**：搭配 Xvfb 提供遠端圖形環境，執行開發工具或圖形化管理程式。見 [無螢幕部署說明](../deployments/linux/README.md)。

## 平台支援

| 角色 | 平台 | 說明 |
| --- | --- | --- |
| 用戶端 | macOS | 提供 Apple Silicon 和 Intel 兩種架構的 DMG 安裝套件。 |
| 用戶端 | Windows | amd64，需要 Microsoft Edge WebView2 Runtime。 |
| 用戶端 | Linux | amd64 / arm64，需要 GTK 3 和 WebKitGTK。 |
| 伺服器 | Windows | x64，Windows 10 或更新版本，共用實體主控台桌面。 |
| 伺服器 | Linux | amd64 / arm64，需要 systemd 使用者服務和 X11 或 Wayland 工作階段。 |

## 快速開始

下載套件已包含伺服器程式、桌面後端及部署指令碼，無需安裝 Go、Node.js 或編譯工具。首次安裝會產生 SSH 主機金鑰和一組連線密碼。標準 SVNC 安裝使用固定的使用者名稱 `vncuser`，獨立 Viewer 和 JumpServer 都使用這組完整的連線密碼，無需用戶端私密金鑰或額外的 VNC 密碼。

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
2. 從開始功能表開啟 **JumpVNC Server**。若沒有「设置」，請以滑鼠右鍵按一下系統匣圖示，選擇「以管理员身份管理」並確認授權。
3. 在「设置 → JumpServer 接入」查看伺服器位址、連接埠和使用者名稱，按一下「复制连接密码」。獨立 Viewer 也在這裡取得密碼。
4. 在「设置 → 高级设置 → SSH 连接」查看主機金鑰指紋。「复制连接信息」只會複製連線參數和指紋，密碼需另外複製。

預設檔案目錄為公用文件下的 `JumpVNC Files`。

`JumpVNC` 服務隨系統啟動。關閉管理視窗、結束系統匣、登出或切換使用者後，服務繼續接受 SSH 和 SFTP 連線。切換實體主控台時，舊桌面連線結束，服務會為目前主控台啟動新的擷取程序。在 Viewer 中重新連線即可存取目前登入畫面或已授權的桌面。解除安裝會移除服務和防火牆規則，保留使用者設定及檔案。

#### Windows 登入

Viewer 共用目前的主控台。升級安裝時會取消註冊舊版 JumpVNC 認證提供者，並停用由 JumpVNC 建立的專用本機帳號，保留其使用者設定與檔案。

#### Linux：執行安裝指令碼

下載對應架構的 tar.gz，在已登入的 X11 或 Wayland 桌面終端機解壓縮並安裝（以下以 amd64 為例）：

```bash
tar -xzf jumpvnc-server-linux-amd64.tar.gz
cd jumpvnc-server-linux-amd64
bash install.sh
```

指令碼會視需要請求 sudo 權限、安裝執行階段程式庫，並設定桌面登入時自動啟動。安裝完成後會列出位址、連接埠、使用者名稱和連線密碼檔案路徑。以安裝時的桌面使用者開啟 `connection-password.txt`，複製完整的一行密碼。執行 `bash /opt/jumpvnc/install.sh --info` 可再次查看連線參數和檔案路徑。

首次連線前，在受控端[查看 SSH 主機指紋](../docs/linux-install.md#查看连接信息)。暫時沒有圖形工作階段時，可執行 `bash install.sh --no-start`，服務會在下次登入桌面時啟動。

目前下載套件基於 Debian 13 建置，支援 amd64 / arm64。其他發行版需要提供相容的 glibc、FFmpeg 及 X11 執行階段程式庫。服務管理與設定見 [Linux 安裝說明](../docs/linux-install.md)，無螢幕部署見 [Xvfb 說明](../deployments/linux/README.md)。

### 3. 連線桌面與傳輸檔案

macOS 開啟對應晶片的 DMG，將 JumpVNC 拖入「應用程式」；Windows 執行 Viewer 安裝程式；Linux 解壓縮後以一般使用者執行套件內的 `sh install.sh`，或使用套件內的 `.deb` / `.rpm` 安裝，再從應用程式選單開啟 JumpVNC。Windows 需要 Microsoft Edge WebView2 Runtime；Linux 需要 GTK 3 和 WebKitGTK，詳見 [用戶端安裝說明](../client/README.md#安装)。

#### 獨立 Viewer

1. 新增連線，協定選擇 **SVNC**，填入連線名稱、可連線的伺服器位址和實際連接埠（預設 `5922`）。「高级设置 → SSH 用户名」保留 `vncuser`。
2. 按一下「保存连接」，再按兩下清單中的連線，依提示輸入完整的連線密碼。Windows 和 macOS 使用者也可以在新增時輸入密碼，勾選「保存连接密码」。
3. 首次連線時，請核對 Viewer 顯示的 SSH 主機指紋與受控端的指紋，確認一致後再信任。

#### 透過 JumpServer

1. 在資產上啟用 **SVNC**，使用 JumpServer 可連線的伺服器位址和實際連接埠（預設 `5922`）。
2. 新增一個「密碼」類型的帳號，使用者名稱填入 `vncuser`，密碼欄填入完整的連線密碼。將這個帳號授權給使用者，使用者從資產清單選擇該帳號連線。

#### 進入桌面後

- 連線到已鎖定的 Windows 桌面時，請在遠端登入畫面手動輸入 Windows 帳號憑證。
- 進入桌面後，按一下標題列的「文件傳輸」瀏覽遠端目錄，從本機檔案管理員拖入檔案上傳，或選取檔案下載到本機。檔案管理需伺服器已啟用 SFTP。
- 視需要在「设置」中切換清晰或視訊模式。目前視窗作用中時，文字剪貼簿會自動雙向同步。

在 Windows 實體桌面以滑鼠右鍵按一下 JumpVNC 系統匣圖示，選擇 **远程连接**，可查看來源位址、連線時間並中斷所選或全部桌面連線。安裝為系統服務後，只有以系統管理員身分開啟的視窗才會顯示「设置」。

更多操作見 [Viewer 使用說明](../client/README.md)。使用公開金鑰和獨立 VNC 密碼的舊版部署請參閱 [相容接入](../docs/protocol.md#71-ssh-本地转发)。

### 升級與變更密碼

JumpVNC Server 不會自動安裝更新，服務程序也不會主動連線檢查更新。

- **Windows**：以滑鼠右鍵按一下 JumpVNC 系統匣圖示，選擇 **关于 → 检查更新**。正式版系統匣程式預設每天檢查一次，每位使用者都可在「关于」中關閉「自动检查更新」。
- **Linux**：執行 `/opt/jumpvnc/bin/jumpvnc-server --check-update` 手動檢查。

Windows 重新執行安裝程式，Linux 以原桌面使用者執行新套件中的 `bash install.sh`。升級會保留原有主機金鑰。

- 如果已使用單一密碼，升級後繼續使用原密碼。
- 從舊版標準公開金鑰設定升級時，安裝程式會先備份原設定（Windows 為 `service.yaml.before-password`，Linux 為 `config.yaml.before-password`），再切換到單一密碼模式。請依照上文重新取得連線密碼。
- 若安裝程式提示需檢查自訂設定，請先核對驗證方式和桌面後端。

Windows 在「设置 → 高级设置 → 连接密码」輸入新密碼，按一下「保存并应用」。Linux 請依照[升級與變更密碼](../docs/linux-install.md#升级与改密)操作。

移轉或變更密碼後，在 JumpServer 資產中為 `vncuser` 設定新密碼，確認使用者已獲得該密碼帳號的授權。獨立 Viewer 在「… → 编辑连接」中更新已儲存的密碼，未儲存密碼時下次連線輸入新密碼即可。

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
