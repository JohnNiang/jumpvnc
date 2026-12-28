package main

import (
	"fmt"
	"unsafe"

	"github.com/jumpserver/jumpvnc/internal/updates"
	"golang.org/x/sys/windows"
)

const (
	idSectionService = 1200 + iota
	idSectionSSH
	idSectionPassword
	idSectionFiles
	idSectionAccess
	idSectionAdvanced
	idSectionConfirm
	idConfirmMode
	idConfirmSeconds
	idConfirmSave
)

type panelLayout struct {
	pages                         map[uintptr][]uintptr
	side                          map[uintptr]bool
	headings                      map[uintptr]bool
	section, current              uintptr
	bodyFont, headingFont         uintptr
	confirmTitleFont, captionFont uintptr
	keyboardFocus                 bool
}

// Page zero is the common header. Settings share the same sidebar.
const settingsSidebar = 1

func panelFont(height int32, weight uintptr) uintptr {
	family := windows.StringToUTF16Ptr("Microsoft YaHei UI")
	h, _, _ := gdi32.NewProc("CreateFontW").Call(uintptr(-height), 0, 0, 0, weight, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(family)))
	return h
}

func (t *windowsTray) createPanelControls() error {
	p := &t.panel
	l := &p.layout
	*l = panelLayout{pages: make(map[uintptr][]uintptr), side: make(map[uintptr]bool), headings: make(map[uintptr]bool), section: idSectionAccess}
	l.bodyFont, l.headingFont = panelFont(14, 400), panelFont(22, 600)
	page := uintptr(0)
	var firstErr error
	add := func(class, text string, id, style, ex, x, y, w, h uintptr) uintptr {
		if firstErr != nil {
			return 0
		}
		if page == 0 {
			style |= wsVisible
		}
		handle, _, err := createWindow.Call(ex, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(class))), uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(text))),
			wsChild|style, x, y, w, h, p.window, id, t.instance, 0)
		if handle == 0 {
			firstErr = fmt.Errorf("create %s control %d: %w", class, id, err)
			return 0
		}
		sendMessage.Call(handle, wmSetFont, l.bodyFont, 0)
		if page != 0 {
			l.pages[page] = append(l.pages[page], handle)
		}
		l.side[handle] = page != menuAbout && x < panelSidebarWidth && y >= panelHeaderHeight
		return handle
	}
	label := func(text string, id, x, y, w, h uintptr) uintptr {
		return add("STATIC", text, id, ssNoPrefix, 0, x, y, w, h)
	}
	heading := func(text string, id, x, y, w uintptr) uintptr {
		h := label(text, id, x, y, w, 35)
		sendMessage.Call(h, wmSetFont, l.headingFont, 0)
		l.headings[h] = true
		return h
	}
	button := func(text string, id, x, y, w uintptr) uintptr {
		return add("BUTTON", text, id, wsTabStop|0x0b, 0, x, y, w, 32)
	} // BS_OWNERDRAW
	edit := func(id, style, x, y, w, h uintptr) uintptr {
		control := add("EDIT", "", id, wsTabStop|style|0x00800000, 0, x, y, w, h) // WS_BORDER
		sendMessage.Call(control, 0x00d3, 3, 8|8<<16)                             // EM_SETMARGINS, left and right
		return control
	}
	heading("JumpVNC", 0, 20, 13, 135)
	configurable := t.canConfigure()
	button("当前连接", menuConnections, 174, 12, 84)
	aboutX := uintptr(266)
	if configurable {
		button("设置", idRemoteBack, 266, 12, 64)
		aboutX = 338
	}
	p.about.tab = button("关于", menuAbout, aboutX, 12, 64)
	p.status = add("STATIC", "", idPanelStatus, ssNoPrefix|2, 0, 510, 20, 230, 23) // SS_RIGHT

	page = menuAbout
	heading(productName, 0, 54, 89, 475)
	if updates.IsStable(t.updates.version) {
		p.about.version = button(t.updates.version, idUpdateVersion, 50, 119, 1)
		p.layout.sizeVersionLink(p.about.version, t.updates.version)
	} else {
		label(t.updates.version, idUpdateVersion, 54, 126, 490, 24)
	}
	p.about.check = button("检查更新", idCheckUpdate, 602, 98, 104)
	p.about.automatic = add("BUTTON", "自动检查更新", idAutomaticUpdate, wsTabStop|3, 0, 54, 166, 128, 26) // BS_AUTOCHECKBOX
	p.about.hint = label("", 0, 192, 171, 514, 24)
	p.about.status = label("", idUpdateStatus, 54, 225, 652, 26)
	p.about.release = button("", idReleaseVersion, 128, 218, 1)
	p.about.notes = add("EDIT", "", idUpdateNotes, esReadOnly|esMultiline|wsVScroll|wsTabStop, 0, 54, 257, 652, 160)

	page = menuConnections
	p.remote.heading = label("桌面连接", idRemoteLabel, 20, 80, 185, 22)
	p.remote.list = add("LISTBOX", "", idRemoteList, wsTabStop|wsVScroll|0x151, 0, 10, 112, panelSidebarWidth-20, 320) // NOTIFY | OWNERDRAWFIXED | HASSTRINGS | NOINTEGRALHEIGHT
	sendMessage.Call(p.remote.list, 0x01a0, 0, 58)                                                                     // LB_SETITEMHEIGHT
	p.remote.title = heading("", idRemoteTitle, 268, 77, 460)
	p.remote.detail = label("", idRemoteDetail, 268, 120, 462, 60)
	p.remote.labels = label("", 0, 268, 190, 101, 146)
	p.remote.info = label("", idRemoteSelected, 390, 190, 330, 146)
	p.remote.disconnect = button("断开连接", idRemoteDisconnect, 268, 382, 106)
	p.remote.all = button("断开全部", idRemoteAll, 614, 382, 106)
	if !configurable {
		return firstErr
	}

	page = settingsSidebar
	label("设置", 0, 20, 80, 176, 24)
	button("JumpServer 接入", idSectionAccess, 12, 116, panelSidebarWidth-24)
	button("服务", idSectionService, 12, 158, panelSidebarWidth-24)
	button("文件传输", idSectionFiles, 12, 200, panelSidebarWidth-24)
	if t.registration != nil {
		button("连接确认", idSectionConfirm, 12, 242, panelSidebarWidth-24)
		button("高级设置", idSectionAdvanced, 12, 284, panelSidebarWidth-24)
	} else {
		button("高级设置", idSectionAdvanced, 12, 242, panelSidebarWidth-24)
	}

	page = idSectionAccess
	heading("JumpServer 接入", 0, 268, 77, 460)
	p.accessInfo = label("", 0, 268, 120, 452, 60)
	label("在 JumpServer 资产中添加密码账号。", 0, 268, 188, 452, 24)
	p.accessUser = label("", 0, 268, 221, 298, 44)
	p.accessPassword = button("复制连接密码", idAccessPassword, 578, 214, 142)
	p.accessGrant = label("", 0, 268, 284, 452, 52)
	p.accessHint = label("", 0, 268, 344, 452, 25)

	page = idSectionAdvanced
	heading("高级设置", 0, 268, 77, 460)
	button("SSH 连接", idSectionSSH, 268, 140, 160)
	button("连接密码", idSectionPassword, 268, 190, 160)

	page = idSectionService
	heading("服务", 0, 268, 77, 440)
	label("服务端版本", 0, 268, 132, 100, 24)
	p.version = label("", idServerVersion, 386, 132, 348, 26)
	label("运行账户", 0, 268, 166, 100, 24)
	label(t.backendRunUser(), idPanelRunUser, 386, 166, 348, 28)
	p.start = button("启动服务", menuStart, 268, 218, 104)
	p.stop = button("停止服务", menuStop, 384, 218, 104)
	p.restart = button("重启服务", menuRestart, 500, 218, 104)
	p.lastError = button("查看日志", menuError, 268, 267, 104)
	button("高级配置", menuConfig, 384, 267, 104)

	page = idSectionSSH
	heading("SSH 连接", 0, 268, 77, 460)
	label("监听地址", 0, 268, 137, 130, 22)
	p.sshListenInput = edit(idSSHListenInput, esAutoHScroll, 268, 165, 246, 30)
	label("用户名", 0, 534, 137, 190, 22)
	p.sshUserInput = edit(idSSHUserInput, esAutoHScroll, 534, 165, 186, 30)
	label("主机密钥指纹", 0, 268, 224, 200, 22)
	p.fingerprint = label("", 0, 268, 254, 452, 48)
	p.sshHint = label("", 0, 268, 308, 452, 34)
	p.connectionCopy = button("复制连接信息", idConnectionCopy, 268, 372, 136)
	p.sshSave = button("保存并应用", idSSHSave, 604, 372, 116)

	page = idSectionPassword
	heading("连接密码", 0, 268, 77, 460)
	label("当前密码", 0, 268, 137, 180, 22)
	p.passwordCurrent = edit(idPasswordCurrent, esReadOnly|esPassword, 268, 165, 315, 30)
	p.passwordShow = button("显示密码", idPasswordShow, 600, 164, 120)
	label("新密码", 0, 268, 220, 180, 22)
	p.passwordInput = edit(idPasswordInput, esPassword|esAutoHScroll, 268, 248, 452, 30)
	p.passwordHint = label("", idPasswordHint, 268, 294, 452, 63)
	p.passwordSave = button("保存并应用", idPasswordSave, 604, 372, 116)

	if t.registration != nil {
		page = idSectionConfirm
		l.confirmTitleFont, l.captionFont = panelFont(20, 600), panelFont(12, 400)
		title := heading("连接确认", 0, 268, 78, 452)
		sendMessage.Call(title, wmSetFont, l.confirmTitleFont, 0)
		row := func(name string, id, y uintptr, options ...string) (uintptr, uintptr) {
			l.headings[label(name, 0, 268, y+6, 180, 24)] = true
			h := add("COMBOBOX", "", id, wsTabStop|cbsDropDownList|wsVScroll, 0, 512, y, 208, 150)
			sendMessage.Call(h, 0x0153, ^uintptr(0), 26) // CB_SETITEMHEIGHT, selection field
			for _, text := range options {
				sendMessage.Call(h, cbAddString, 0, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(text))))
			}
			hint := label("", 0, 268, y+44, 452, 38)
			sendMessage.Call(hint, wmSetFont, l.captionFont, 0)
			return h, hint
		}
		p.confirmMode, p.confirmHint = row("确认方式", idConfirmMode, 132, "无需确认", "始终确认", "仅有人使用时确认")
		p.confirmSeconds, p.confirmWaitHint = row("等待时间", idConfirmSeconds, 244, "15 秒", "30 秒", "60 秒")
		p.confirmSave = button("保存并应用", idConfirmSave, 604, 372, 116)
	}
	page = idSectionFiles
	heading("文件传输", 0, 268, 77, 460)
	label("访问模式", 0, 268, 137, 180, 22)
	p.sftpMode = add("COMBOBOX", "", idSFTPMode, wsTabStop|cbsDropDownList|wsVScroll, 0, 268, 165, 195, 176)
	for _, label := range []string{"关闭", "读写", "只读", "只写"} {
		text := windows.StringToUTF16Ptr(label)
		sendMessage.Call(p.sftpMode, cbAddString, 0, uintptr(unsafe.Pointer(text)))
	}
	p.rootLabel = label("根目录", 0, 268, 220, 180, 22)
	p.rootInput = edit(idRootInput, esAutoHScroll, 268, 248, 345, 30)
	p.rootBrowse = button("浏览…", idRootBrowse, 625, 247, 95)
	p.rootHint = label("", idRootHint, 268, 294, 452, 63)
	p.rootSave = button("保存并应用", idRootSave, 604, 372, 116)
	return firstErr
}

func (t *windowsTray) setPanelPage(next uintptr) {
	p := &t.panel
	l := &p.layout
	if l.current == next {
		return
	}
	if l.current == idSectionSSH {
		setControlText(p.sshHint, "")
	}
	if l.current == idSectionPassword {
		p.hidePassword()
		setControlText(p.passwordInput, "")
	}
	if next == idSectionService {
		setControlText(p.version, t.serverVersion())
	}
	l.current = next
	settings := next != menuConnections && next != menuAbout
	if settings {
		l.section = next
	}
	for page, handles := range l.pages {
		for _, h := range handles {
			show := page == next || (page == settingsSidebar && settings)
			cmd := uintptr(swHide)
			if show {
				cmd = 5
			}
			showWindow.Call(h, cmd)
		}
	}
	// Redraw tab selection and the divider after changing visible controls.
	user32.NewProc("RedrawWindow").Call(p.window, 0, 0, 0x85) // INVALIDATE | ERASE | ALLCHILDREN
}

// Keep the clickable area and focus ring close to the actual version text.
func (l *panelLayout) sizeVersionLink(h uintptr, version string) {
	width := panelTextWidth(h, l.bodyFont, version)
	user32.NewProc("SetWindowPos").Call(h, 0, 0, 0, width+8, 32, 0x16) // NOMOVE | NOZORDER | NOACTIVATE
}

func panelTextWidth(h, font uintptr, text string) uintptr {
	dc, _, _ := user32.NewProc("GetDC").Call(h)
	prev, _, _ := panelSelect.Call(dc, font)
	var rect panelRect
	panelDrawText.Call(dc, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(text))), ^uintptr(0),
		uintptr(unsafe.Pointer(&rect)), 0xc20) // DT_CALCRECT | DT_SINGLELINE | DT_NOPREFIX
	panelSelect.Call(dc, prev)
	user32.NewProc("ReleaseDC").Call(h, dc)
	return uintptr(rect.Right)
}

func (l *panelLayout) dispose() {
	for _, h := range []uintptr{l.bodyFont, l.headingFont, l.confirmTitleFont, l.captionFont} {
		if h != 0 {
			gdi32.NewProc("DeleteObject").Call(h)
		}
	}
}
