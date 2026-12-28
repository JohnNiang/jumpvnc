package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Win32 COLORREF values are BGR. Match the Viewer text, accent and dividers.
const (
	panelInk          = 0x3c3b30
	panelMuted        = 0x5c6355
	panelGreen        = 0x758717
	panelMint         = 0xeef5e5
	panelLine         = 0xe8e9e6
	panelSide         = 0xf8f9f7
	panelWhite        = 0xffffff
	serverPrimary     = 0x637811
	serverDanger      = 0x383db2
	serverDivider     = 0xe2e3dc
	serverText        = 0x323123
	serverSecondary   = 0x6a6759
	panelHeaderHeight = 58
	panelSidebarWidth = 232
)

type panelRect struct{ Left, Top, Right, Bottom int32 }
type panelDrawItem struct {
	Type, ID, Item, Action, State uint32
	Window, DC                    uintptr
	Rect                          panelRect
	Data                          uintptr
}

// The window procedure receives a pointer to a DRAWITEMSTRUCT owned by Windows.
func readPanelDrawItem(addr uintptr) (panelDrawItem, bool) {
	var item panelDrawItem
	err := windows.ReadProcessMemory(windows.CurrentProcess(), addr, (*byte)(unsafe.Pointer(&item)), unsafe.Sizeof(item), nil)
	return item, err == nil
}

var (
	panelSetTextColor = gdi32.NewProc("SetTextColor")
	panelSetBrush     = gdi32.NewProc("SetDCBrushColor")
	panelFillRect     = user32.NewProc("FillRect")
	panelDrawText     = user32.NewProc("DrawTextW")
	panelSelect       = gdi32.NewProc("SelectObject")
	panelTextMode     = gdi32.NewProc("SetBkMode")
)

func panelBrush(dc, color uintptr) uintptr {
	panelSetBrush.Call(dc, color)
	b, _, _ := getStockObject.Call(18) // DC_BRUSH
	return b
}
func panelFill(dc uintptr, r panelRect, color uintptr) {
	panelFillRect.Call(dc, uintptr(unsafe.Pointer(&r)), panelBrush(dc, color))
}
func panelButtonSurface(dc uintptr, r panelRect, fill, border uintptr) {
	panelRoundedSurface(dc, r, fill, border, 4)
}
func panelRoundedSurface(dc uintptr, r panelRect, fill, border, radius uintptr) {
	brush := panelBrush(dc, fill)
	pen, _, _ := getStockObject.Call(19) // DC_PEN
	oldPen, _, _ := panelSelect.Call(dc, pen)
	oldBrush, _, _ := panelSelect.Call(dc, brush)
	gdi32.NewProc("SetDCPenColor").Call(dc, border)
	gdi32.NewProc("RoundRect").Call(dc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom), 2*radius, 2*radius)
	panelSelect.Call(dc, oldBrush)
	panelSelect.Call(dc, oldPen)
}

func drawServerAction(d *panelDrawItem, primary, focus bool) {
	bg, border, fg := uintptr(panelWhite), uintptr(serverDivider), uintptr(serverText)
	switch {
	case d.State&4 != 0: // ODS_DISABLED
		fg = 0x858a85
	case primary:
		bg, fg = serverPrimary, panelWhite
		if d.State&1 != 0 {
			bg = 0x4b5a09
		}
		border = bg
	case d.State&1 != 0: // ODS_SELECTED
		bg = panelMint
	}
	r := d.Rect
	panelFill(d.DC, r, panelWhite)
	if focus && d.State&0x10 != 0 { // ODS_FOCUS
		border = serverPrimary
		if primary {
			border = 0x4b5a09
		}
	}
	panelRoundedSurface(d.DC, r, bg, border, 6)
	if focus && d.State&0x10 != 0 {
		inner := panelRect{r.Left + 1, r.Top + 1, r.Right - 1, r.Bottom - 1}
		panelRoundedSurface(d.DC, inner, bg, border, 5)
	}
	font, _, _ := sendMessage.Call(d.Window, 0x0031, 0, 0) // WM_GETFONT
	prev, _, _ := panelSelect.Call(d.DC, font)
	panelTextMode.Call(d.DC, 1)
	panelText(d.DC, controlText(d.Window), r, fg, 0x25)
	panelSelect.Call(d.DC, prev)
}

func (p *managementWindow) paintBackground(dc uintptr) {
	panelFill(dc, panelRect{0, 0, managementWidth, managementHeight}, panelWhite)
	panelFill(dc, panelRect{0, panelHeaderHeight - 1, managementWidth, panelHeaderHeight}, panelLine)
	if p.layout.current == menuAbout {
		panelFill(dc, panelRect{54, 205, 706, 206}, panelLine)
		return
	}
	panelFill(dc, panelRect{0, panelHeaderHeight, panelSidebarWidth, managementHeight}, panelSide)
	panelFill(dc, panelRect{panelSidebarWidth - 1, panelHeaderHeight, panelSidebarWidth, managementHeight}, panelLine)
	if p.layout.current == idSectionConfirm {
		for _, y := range []int32{218, 330} {
			panelFill(dc, panelRect{268, y, 720, y + 1}, serverDivider)
		}
	}
}

func (p *managementWindow) controlBrush(dc, h uintptr) uintptr {
	bg, fg := uintptr(panelWhite), uintptr(panelMuted)
	if p.layout.side[h] {
		bg = panelSide
	}
	if p.layout.headings[h] || h == p.remote.info {
		fg = panelInk
	}
	if p.layout.current == idSectionConfirm && !p.layout.side[h] {
		fg = serverText
		if h == p.confirmHint || h == p.confirmWaitHint {
			fg = serverSecondary
		}
	}
	if h == p.status && controlText(h) == "服务 · 运行中" {
		fg = panelGreen
	}
	if h == p.about.status {
		fg = panelInk
		if p.about.failed {
			fg = 0x383db2
		}
	}
	if h == p.passwordCurrent {
		bg = panelSide
	}
	return serverControlBrush(dc, fg, bg)
}

func serverControlBrush(dc, fg, bg uintptr) uintptr {
	panelSetTextColor.Call(dc, fg)
	gdi32.NewProc("SetBkColor").Call(dc, bg)
	return panelBrush(dc, bg)
}

func panelText(dc uintptr, s string, r panelRect, color, flags uintptr) {
	panelSetTextColor.Call(dc, color)
	panelDrawText.Call(dc, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(s))), ^uintptr(0), uintptr(unsafe.Pointer(&r)), flags|0x800|0x8000) // NOPREFIX | END_ELLIPSIS
}

// Observe input before IsDialogMessage consumes navigation keys.
func (p *managementWindow) updateFocusCue(msg windowMessage) {
	var keyboard bool
	switch msg.message {
	case 0x0100: // WM_KEYDOWN
		if msg.wParam != 0x09 && (msg.wParam < 0x25 || msg.wParam > 0x28) { // Tab or arrow keys
			return
		}
		keyboard = true
	case 0x0201, 0x0203, 0x0204: // WM_LBUTTONDOWN, WM_LBUTTONDBLCLK, WM_RBUTTONDOWN
	default:
		return
	}
	if p.layout.keyboardFocus == keyboard {
		return
	}
	if msg.window != p.window {
		if child, _, _ := user32.NewProc("IsChild").Call(p.window, msg.window); child == 0 {
			return
		}
	}
	p.layout.keyboardFocus = keyboard
	if focus, _, _ := user32.NewProc("GetFocus").Call(); focus != 0 {
		user32.NewProc("InvalidateRect").Call(focus, 0, 0)
	}
}

func (p *managementWindow) drawItem(d *panelDrawItem) bool {
	if d.Type == 4 && d.ID == idConfirmSave {
		drawServerAction(d, true, p.layout.keyboardFocus)
		return true
	}
	if d.Type != 2 && d.Type != 4 {
		return false
	} // ODT_LISTBOX, ODT_BUTTON
	r := d.Rect
	bg, fg := uintptr(panelWhite), uintptr(panelInk)
	panelTextMode.Call(d.DC, 1) // TRANSPARENT
	prev, _, _ := panelSelect.Call(d.DC, p.layout.bodyFont)
	defer panelSelect.Call(d.DC, prev)
	if d.Type == 2 {
		if d.ID != idRemoteList {
			return false
		}
		if d.Item >= uint32(len(p.remote.rows)) {
			panelFill(d.DC, r, panelSide)
			return true
		}
		row := p.remote.rows[d.Item]
		bg = panelSide
		if d.State&1 != 0 {
			bg = panelMint
			fg = panelGreen
		}
		panelFill(d.DC, r, bg)
		if d.State&1 != 0 {
			panelFill(d.DC, panelRect{r.Left, r.Top + 6, r.Left + 3, r.Bottom - 6}, panelGreen)
		}
		top := r
		top.Left += 13
		top.Right -= 8
		top.Top += 5
		top.Bottom = r.Top + 31
		name := row.User
		if name == "" {
			name = "桌面连接"
		}
		panelText(d.DC, name, top, fg, 0x24)
		top.Top = r.Top + 30
		top.Bottom = r.Bottom - 4
		panelText(d.DC, row.Address, top, panelMuted, 0x24)
	} else if d.ID == idUpdateVersion || d.ID == idReleaseVersion {
		fg = 0x637811 // #117863
		if d.State&1 != 0 {
			fg = 0x4b5a09
		}
		panelFill(d.DC, r, panelWhite)
		panelText(d.DC, controlText(d.Window), r, fg, 0x25)
		panelFill(d.DC, panelRect{r.Left + 4, r.Bottom - 7, r.Right - 4, r.Bottom - 6}, fg)
	} else {
		id := uintptr(d.ID)
		section := id == idSectionService || id == idSectionConfirm || id == idSectionFiles || id == idSectionAccess || id == idSectionAdvanced
		tab := id == menuConnections || id == idRemoteBack || id == menuAbout
		selected := id == p.layout.current || (id == idRemoteBack && p.layout.current != menuConnections && p.layout.current != menuAbout)
		if id == idSectionAdvanced && p.layout.current >= idSectionSSH && p.layout.current <= idSectionPassword {
			selected = true
		}
		if section {
			bg = panelSide
		}
		if selected {
			bg = panelMint
			fg = panelGreen
		}
		if d.State&1 != 0 {
			bg = panelLine
		}
		if d.State&4 != 0 {
			fg = 0x858a85
		}
		border := bg
		if !tab && !section {
			border = panelLine
			if (id == idSSHSave || id == idPasswordSave || id == idRootSave) && d.State&4 == 0 {
				bg, border, fg = panelGreen, panelGreen, panelWhite
			}
			if id == idCheckUpdate && p.about.download && d.State&4 == 0 {
				bg, fg = 0x637811, panelWhite
				if d.State&1 != 0 {
					bg = 0x4b5a09
				}
				border = bg
			}
		}
		surface := uintptr(panelWhite)
		if section {
			surface = panelSide
		}
		panelFill(d.DC, r, surface)
		panelButtonSurface(d.DC, r, bg, border)
		if id == menuAbout && p.about.unread {
			panelButtonSurface(d.DC, panelRect{r.Right - 12, r.Top + 6, r.Right - 6, r.Top + 12}, 0x383db2, 0x383db2)
		}
		if selected && tab {
			panelFill(d.DC, panelRect{r.Left + 9, r.Bottom - 2, r.Right - 9, r.Bottom}, panelGreen)
		}
		flags := uintptr(0x25) // SINGLELINE | VCENTER | CENTER
		if section {
			r.Left += 14
			flags = 0x24
		}
		panelText(d.DC, controlText(d.Window), r, fg, flags)
	}
	if p.layout.keyboardFocus && d.State&0x10 != 0 { // ODS_FOCUS
		r = d.Rect
		r.Left += 3
		r.Top += 3
		r.Right -= 3
		r.Bottom -= 3
		outline := uintptr(panelGreen)
		if fg == panelWhite {
			outline = panelWhite
		}
		user32.NewProc("FrameRect").Call(d.DC, uintptr(unsafe.Pointer(&r)), panelBrush(d.DC, outline))
	}
	return true
}
