package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"github.com/jumpserver/jumpvnc/internal/sshgateway"
	"github.com/jumpserver/jumpvnc/internal/vnc"
	"golang.org/x/sys/windows"
)

const confirmPipe = "\\\\.\\pipe\\JumpVNC-Confirmation-v1"

type prompt struct {
	User, Address string
	Until         time.Time
}

func validTray(c net.Conn, session uint32) bool {
	h := windows.Handle(c.(interface{ Fd() uintptr }).Fd())
	var id, pid uint32
	ok, _, _ := pipeClientSession.Call(uintptr(h), uintptr(unsafe.Pointer(&id)))
	if ok == 0 || id != session || windows.GetNamedPipeClientProcessId(h, &pid) != nil {
		return false
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(process)
	path := make([]uint16, 32768)
	size := uint32(len(path))
	exe, err := os.Executable()
	return err == nil && windows.QueryFullProcessImageName(process, 0, &path[0], &size) == nil && strings.EqualFold(exe, windows.UTF16ToString(path[:size]))
}

func confirmConsole(ctx context.Context, user, addr, mode string, _ int) sshgateway.Decision {
	session := windows.WTSGetActiveConsoleSessionId()
	active, known := vnc.ConsolePresence(session)
	if decision := consoleDecision(mode, active, known); decision != "" {
		return decision
	}
	event, err := windows.CreateEvent(nil, 1, 1, windows.StringToUTF16Ptr("Global\\JumpVNC-Confirming"))
	if event != 0 {
		defer windows.CloseHandle(event)
	}
	if err != nil {
		return sshgateway.Unavailable
	}
	// A local-only per-prompt pipe. Only the installed tray in the active console
	// may answer. A stale reply never applies to a subsequent request.
	listener, err := winio.ListenPipe(confirmPipe, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;SY)(A;;0x12019b;;;IU)"})
	if err != nil {
		return sshgateway.Unavailable
	}
	defer listener.Close()
	stop := time.AfterFunc(2500*time.Millisecond, func() { listener.Close() })
	defer stop.Stop()
	until, _ := ctx.Deadline()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if ok, known := vnc.ConsolePresence(session); !known || !ok {
					cancel()
					return
				}
			}
		}
	}()
	defer context.AfterFunc(ctx, func() { listener.Close() })()
	for {
		conn, err := listener.Accept()
		if err != nil {
			return sshgateway.Unavailable
		}
		if !validTray(conn, session) {
			conn.Close()
			continue
		}
		stop.Stop()
		defer conn.Close()
		defer context.AfterFunc(ctx, func() { conn.Close() })()
		conn.SetDeadline(until)
		if json.NewEncoder(conn).Encode(prompt{user, addr, until}) != nil {
			return sshgateway.Unavailable
		}
		var decision sshgateway.Decision
		err = json.NewDecoder(io.LimitReader(conn, 128)).Decode(&decision)
		if !time.Now().Before(until) {
			return sshgateway.Expired
		}
		if ok, known := vnc.ConsolePresence(session); err != nil || !ok || !known || ctx.Err() != nil {
			return sshgateway.Unavailable
		}
		return decision
	}
}

func watchConfirmation(ctx context.Context, instance uintptr) {
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	path := windows.StringToUTF16Ptr(confirmPipe)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			ready, _, _ := kernel32.NewProc("WaitNamedPipeW").Call(uintptr(unsafe.Pointer(path)), 1)
			if ready != 0 {
				readConfirmation(ctx, instance)
			}
		}
	}
}

func readConfirmation(ctx context.Context, instance uintptr) {
	ctx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()
	conn, err := winio.DialPipeAccessImpLevel(ctx, confirmPipe, windows.FILE_READ_DATA|windows.FILE_WRITE_DATA|windows.SYNCHRONIZE, winio.PipeImpLevelIdentification)
	if err != nil {
		return
	}
	defer conn.Close()
	service, err := openManagedWindowsService(windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return
	}
	status, err := service.Query()
	service.Close()
	var pid uint32
	if err != nil || windows.GetNamedPipeServerProcessId(windows.Handle(conn.(interface{ Fd() uintptr }).Fd()), &pid) != nil || pid == 0 || pid != status.ProcessId {
		return
	}
	var p prompt
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if json.NewDecoder(io.LimitReader(conn, 4096)).Decode(&p) != nil {
		return
	}
	conn.SetDeadline(p.Until)
	go func() { var b [1]byte; conn.Read(b[:]); cancel() }()
	result := showConfirmation(ctx, instance, p)
	if ctx.Err() == nil {
		json.NewEncoder(conn).Encode(result)
	}
}

const (
	promptResult     = 0x8008
	idPromptView     = 3
	idPromptControl  = 4
	idPromptLabel    = 5
	idPromptCounter  = 6
	idPromptProgress = 7
	windowUserData   = ^uintptr(20) // GWLP_USERDATA
)

var getWindowLong = user32.NewProc("GetWindowLongW")

var promptProc = windows.NewCallback(func(hwnd, msg, w, l uintptr) uintptr {
	switch msg {
	case wmClose:
		postMessage.Call(hwnd, promptResult, idCancel, 0)
		return 0
	case wmCommand:
		if w == idCancel || w == idPromptView || w == idPromptControl {
			postMessage.Call(hwnd, promptResult, w, 0)
		}
		return 0
	case 0x0138: // WM_CTLCOLORSTATIC
		id, _, _ := user32.NewProc("GetDlgCtrlID").Call(l)
		fg := uintptr(serverText)
		if id == idPromptLabel || id == idPromptCounter {
			fg = serverSecondary
			if id == idPromptCounter && promptExpiring(hwnd) {
				fg = serverDanger
			}
		}
		return serverControlBrush(w, fg, panelWhite)
	case 0x002b: // WM_DRAWITEM
		d, ok := readPanelDrawItem(l)
		if !ok {
			break
		}
		if d.ID == idPromptProgress {
			width, _, _ := getWindowLong.Call(d.Window, windowUserData)
			panelFill(d.DC, d.Rect, serverDivider)
			d.Rect.Right = int32(width)
			color := uintptr(serverPrimary)
			if promptExpiring(hwnd) {
				color = serverDanger
			}
			panelFill(d.DC, d.Rect, color)
		} else {
			drawServerAction(&d, d.ID == idPromptControl, true)
		}
		return 1
	}
	r, _, _ := defWindowProc.Call(hwnd, msg, w, l)
	return r
})

func promptExpiring(hwnd uintptr) bool {
	seconds, _, _ := getWindowLong.Call(hwnd, windowUserData)
	return seconds <= 5
}

func showConfirmation(ctx context.Context, instance uintptr, p prompt) sshgateway.Decision {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	icon, _, _ := loadIcon.Call(instance, jumpVNCIconID)
	cursor, _, _ := loadCursor.Call(0, idcArrow)
	cls := windowClass{instance: instance, className: windows.StringToUTF16Ptr("JumpVNC.Confirmation"),
		callback: promptProc, brush: 6, icon: icon, smallIcon: icon, cursor: cursor}
	cls.size = uint32(unsafe.Sizeof(cls))
	if atom, _, err := registerClass.Call(uintptr(unsafe.Pointer(&cls))); atom == 0 && !errors.Is(err, windows.ERROR_CLASS_ALREADY_EXISTS) {
		return sshgateway.Unavailable
	}
	title, body, caption := panelFont(16, 600), panelFont(14, 400), panelFont(12, 400)
	for _, font := range []uintptr{title, body, caption} {
		defer gdi32.NewProc("DeleteObject").Call(font)
	}
	// Allow long identities to use more room without widening ordinary prompts.
	valueWidth := max(panelTextWidth(0, body, p.User), panelTextWidth(0, body, p.Address))
	content := min(max(valueWidth+92, 384), 560)
	const style, topmost = wsCaption | wsSysMenu | wsClipChildren, 8
	rect := panelRect{Right: int32(content + 48), Bottom: 264}
	if ok, _, _ := adjustWindowRectEx.Call(uintptr(unsafe.Pointer(&rect)), style, 0, topmost); ok == 0 {
		return sshgateway.Unavailable
	}
	width, height := uintptr(rect.Right-rect.Left), uintptr(rect.Bottom-rect.Top)
	metric := func(i uintptr) uintptr { n, _, _ := user32.NewProc("GetSystemMetrics").Call(i); return n }
	h, _, _ := createWindow.Call(topmost, uintptr(unsafe.Pointer(cls.className)), uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("JumpVNC"))), style,
		(metric(0)-width)/2, (metric(1)-height)/2, width, height, 0, 0, instance, 0)
	if h == 0 {
		return sshgateway.Unavailable
	}
	defer destroyWindow.Call(h)
	failed := false
	add := func(class, text string, id, style, font, x, y, width, height uintptr) uintptr {
		child, _, _ := createWindow.Call(0, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(class))), uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(text))),
			wsChild|wsVisible|style, x, y, width, height, h, id, instance, 0)
		if child == 0 {
			failed = true
			return 0
		}
		sendMessage.Call(child, wmSetFont, font, 0)
		return child
	}
	add("STATIC", "远程连接请求", 0, ssNoPrefix, title, 24, 18, content, 26)
	row := func(label, value string, y uintptr) {
		add("STATIC", label, idPromptLabel, ssNoPrefix, body, 24, y, 80, 24)
		add("STATIC", value, 0, ssNoPrefix|0x4000, body, 112, y, content-88, 24) // SS_ENDELLIPSIS
	}
	row("连接账号", p.User, 60)
	row("来源地址", p.Address, 90)
	add("STATIC", "允许控制后，对方可在已有权限内操作你的电脑。", idPromptLabel, ssNoPrefix, caption, 24, 126, content, 22)
	bar := add("STATIC", "", idPromptProgress, 0x0d, 0, 24, 158, content, 4) // SS_OWNERDRAW
	counter := add("STATIC", "", idPromptCounter, ssNoPrefix, caption, 24, 170, content, 22)
	const buttonStyle = wsTabStop | 0x0b // BS_OWNERDRAW
	deny := add("BUTTON", "拒绝", idCancel, buttonStyle, body, 24, 208, 88, 32)
	view := add("BUTTON", "仅查看", idPromptView, buttonStyle, body, content-176, 208, 88, 32)
	control := add("BUTTON", "允许控制", idPromptControl, buttonStyle, body, content-80, 208, 104, 32)
	if failed {
		return sshgateway.Unavailable
	}
	if timer, _, _ := setTimer.Call(h, 1, 200, 0); timer == 0 {
		return sshgateway.Unavailable
	}
	defer killTimer.Call(h, 1)
	total := time.Until(p.Until)
	if total <= 0 {
		return sshgateway.Expired
	}
	last := 0
	setData := user32.NewProc("SetWindowLongW")
	invalidate := user32.NewProc("InvalidateRect")
	update := func(left time.Duration) {
		seconds := int((left + time.Second - 1) / time.Second)
		if seconds != last {
			setData.Call(h, windowUserData, uintptr(seconds))
			setControlText(counter, fmt.Sprintf("%d 秒后自动拒绝", seconds))
			last = seconds
		}
		setData.Call(bar, windowUserData, uintptr(min(left, total)*time.Duration(content)/total))
		invalidate.Call(bar, 0, 0)
	}
	update(total)
	showServerWindow(h)
	user32.NewProc("SetFocus").Call(deny)
	var msg windowMessage
	for ctx.Err() == nil {
		r, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 || ctx.Err() != nil {
			return sshgateway.Unavailable
		}
		left := time.Until(p.Until)
		if left <= 0 {
			return sshgateway.Expired
		}
		if msg.window == h && msg.message == wmTimer {
			update(left)
			continue
		}
		if msg.window == h && msg.message == promptResult {
			switch msg.wParam {
			case idPromptView:
				return sshgateway.View
			case idPromptControl:
				return sshgateway.Control
			}
			return sshgateway.Rejected
		}
		if msg.message == 0x100 { // WM_KEYDOWN
			switch msg.wParam {
			case 27: // Escape
				return sshgateway.Rejected
			case 13: // Enter activates only the focused action, defaulting to refusal.
				switch msg.window {
				case view:
					return sshgateway.View
				case control:
					return sshgateway.Control
				}
				return sshgateway.Rejected
			}
		}
		if handled, _, _ := isDialogMessage.Call(h, uintptr(unsafe.Pointer(&msg))); handled == 0 {
			translateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}
	return sshgateway.Unavailable
}
