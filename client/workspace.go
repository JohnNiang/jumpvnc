package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"log"
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	tabBarHeight       = 42
	managerWindowTitle = "JumpVNC · 连接管理"
)

var networkStatus = mygo.NewEvent[float32]("tab-network-status")
var toggleFiles = mygo.NewEvent[bool]("toggle-file-transfer")
var desktopForeground = mygo.NewEvent[bool]("desktop-foreground")
var desktopFullScreen = mygo.NewEvent[bool]("desktop-fullscreen")
var viewerFileDrop = mygo.NewEvent[mygo.FileDropEvent]("viewer-file-drop")
var libraryTitleBar = mygo.NewEvent[libraryHeader]("library-titlebar")
var libraryShown = mygo.NewEvent[bool]("library-shown")

type libraryHeader struct {
	Insets     ui.TitleBar
	FullScreen bool
	Tabs       []libraryTab
}

type libraryTab struct {
	ID     string
	Title  string
	Online bool
	Color  string
}

// Match the connection library's grid and monitor symbols.
var (
	libraryIcon        = tabIcon("M3 3h7v7H3z M14 3h7v7h-7z M3 14h7v7H3z M14 14h7v7h-7z")
	desktopIcon        = tabIcon("M5 4h14q2 0 2 2v9q0 2-2 2H5q-2 0-2-2V6q0-2 2-2z M12 17v4 M8 21h8")
	filesIcon          = tabIcon("M4 4h5l3 3h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2Z M12 17v-7m-3 3 3-3 3 3")
	exitFullScreenIcon = tabIcon("M3 9h6V3 M15 3v6h6 M21 15h-6v6 M9 21v-6H3")
	closeIcon          = tabIcon("M6 6l12 12 M18 6L6 18")
)

func tabIcon(path string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="` + path + `"/></svg>`))
}

type workspaceTab struct {
	id             string // Identifies this open tab, not the asset or its launch ticket.
	serverID       string
	title          string
	view           *mygo.WebView
	online         bool
	signal         int
	filesAvailable bool
	filesOpen      bool
	transferring   bool
}

func (m *Manager) showWindow() {
	if m.window != nil && !m.window.IsDestroyed() {
		return
	}
	m.libraryLabel, m.closeLabel, m.networkLabel = "连接管理", "关闭", "网络状态"
	m.filesLabel = "文件传输"
	win := mygo.NewWindow(mygo.WindowOptions{
		Title: managerWindowTitle, Width: 1180, Height: 780, MinWidth: 880, MinHeight: 580,
		TitleBarStyle: mygo.TitleBarHidden, TitleBarHeight: tabBarHeight,
		TrafficLightPosition: &mygo.Point{X: 14, Y: 14},
		StateKey:             "connection-manager", Content: ui.View(m.drawWorkspace),
	})
	m.window = win
	win.OnClose(m.confirmWindowClose)
	fullScreenChanged := func() {
		desktopFullScreen.Emit(win, win.IsFullScreen())
		m.syncLibraryBar()
		win.Invalidate()
	}
	win.OnEnterFullScreen(fullScreenChanged)
	win.OnLeaveFullScreen(fullScreenChanged)
	win.OnFileDrop(func(event *mygo.FileDropEvent) {
		tab := m.selectedDesktop()
		if tab == nil || !tab.filesOpen || !tab.filesAvailable || tab.transferring {
			return
		}
		// MyGo reports both native and WebView drops relative to the window.
		drop := *event
		if m.nativeTabBarVisible(win.IsFullScreen()) {
			drop.Y -= tabBarHeight
			if drop.Y < 0 {
				return
			}
		}
		viewerFileDrop.EmitPage(tab.view.Page(), drop)
	})
	win.OnClosed(func() {
		for _, tab := range m.tabs {
			m.viewer.detach(tab.view.Page())
		}
		m.tabs, m.selected = nil, 0
		m.viewer.mu.Lock()
		m.viewer.front = nil
		m.viewer.mu.Unlock()
	})
	home, err := win.NewWebView(mygo.WebViewOptions{URL: "/"})
	if err != nil {
		log.Printf("打开连接管理页: %v", err)
		win.Close()
		return
	}
	// The manager page lives in a web view, whose page title does not update
	// the native window title on its own.
	home.Page().OnPageTitleUpdated(func(e *mygo.TitleEvent) {
		win.SetTitle(e.Title)
	})
	m.tabs = []*workspaceTab{{view: home}}
	win.Invalidate()
}

func (m *Manager) SetExitPreference(ctx context.Context, confirm bool, locale string) {
	mygo.RunOnMain(func() {
		if len(m.tabs) > 0 && mygo.CallerPage(ctx) == m.tabs[0].view.Page() {
			m.confirmExit, m.locale = confirm, locale
			m.window.Invalidate()
		}
	})
}

func (m *Manager) connectedDesktops() int {
	count := 0
	for _, tab := range m.tabs {
		if tab.online {
			count++
		}
	}
	return count
}

func (m *Manager) confirmWindowClose(e *mygo.CloseEvent) {
	if !m.confirmClose(nil, mygo.Dialog.Message) {
		e.PreventDefault()
	}
}

// A nil tab means the whole window. A native dialog can dispatch more close
// events while it waits, so both paths share the same guard.
func (m *Manager) confirmClose(tab *workspaceTab, ask func(mygo.MessageOptions) (mygo.MessageResult, error)) bool {
	if m.confirmingExit {
		return false
	}
	opts := mygo.MessageOptions{
		Parent: m.window, Type: mygo.MessageQuestion,
		DefaultButton: 0, CancelButton: 0, DestructiveButtons: []int{1},
	}
	if tab != nil {
		if !tab.transferring {
			return true
		}
		opts.Message = fmt.Sprintf("关闭标签页“%s”？", tab.title)
		opts.Buttons = []string{"取消", "中断并关闭"}
		if m.locale == "en" {
			opts.Message = fmt.Sprintf("Close the “%s” tab?", tab.title)
			opts.Buttons = []string{"Cancel", "Stop transfer and close"}
		}
	} else {
		count := m.connectedDesktops()
		if !m.confirmExit || count == 0 {
			return true
		}
		opts.Message = fmt.Sprintf("断开 %d 个远程桌面连接？", count)
		opts.Buttons = []string{"取消", "断开并关闭"}
		if m.locale == "en" {
			opts.Message = fmt.Sprintf("Disconnect %d remote desktops?", count)
			if count == 1 {
				opts.Message = "Disconnect 1 remote desktop?"
			}
			opts.Buttons = []string{"Cancel", "Disconnect and close"}
		}
	}
	if tab != nil || slices.ContainsFunc(m.tabs, func(t *workspaceTab) bool { return t.transferring }) {
		opts.Detail = "关闭将中断正在进行的文件传输。"
		if m.locale == "en" {
			opts.Detail = "Closing will interrupt file transfers in progress."
		}
	}
	m.confirmingExit = true
	result, err := ask(opts)
	m.confirmingExit = false
	return err == nil && result.Button == 1
}

func (m *Manager) SetTabLabels(ctx context.Context, library, close, network, files string) {
	mygo.RunOnMain(func() {
		if len(m.tabs) > 0 && m.tabs[0].view.Page() == mygo.CallerPage(ctx) {
			m.libraryLabel, m.closeLabel, m.networkLabel = library, close, network
			m.filesLabel = files
			m.syncLibraryBar()
			m.window.Invalidate()
		}
	})
}

func (m *Manager) ToggleFullScreen(ctx context.Context) {
	page := mygo.CallerPage(ctx)
	mygo.RunOnMain(func() {
		// A pending IPC request may arrive after the user switched or closed tabs.
		if ctx.Err() != nil || len(m.tabs) == 0 || page != m.tabs[m.selected].view.Page() {
			return
		}
		if m.selected == 0 {
			m.window.SetFullScreen(false)
		} else if m.selectedDesktop() != nil {
			m.window.ToggleFullScreen()
		}
	})
}

func (m *Manager) SetTabSignal(ctx context.Context, online bool, signal int) {
	if signal < 0 || signal > 4 {
		return
	}
	page := mygo.CallerPage(ctx)
	mygo.RunOnMain(func() {
		for i, tab := range m.tabs {
			if i == 0 || tab.view.Page() != page {
				continue
			}
			if tab.online != online || tab.signal != signal {
				tab.online, tab.signal = online, signal
				m.syncLibraryBar()
				m.window.Invalidate()
			}
			return
		}
	})
}

func (m *Manager) SetTabFiles(ctx context.Context, available, open, transferring bool) {
	page := mygo.CallerPage(ctx)
	mygo.RunOnMain(func() {
		for _, tab := range m.tabs {
			if tab.view.Page() == page {
				if tab.filesAvailable != available || tab.filesOpen != open || tab.transferring != transferring {
					tab.filesAvailable, tab.filesOpen, tab.transferring = available, open, transferring
					if tab == m.selectedDesktop() {
						m.window.Invalidate()
					}
				}
				return
			}
		}
	})
}

func (m *Manager) openTab(server Server) error { return m.openViewerTab(server, nil) }

func filterViewerContextMenu(e *mygo.ContextMenuEvent) {
	// Reload would start a second connection while this tab still owns the first.
	// Only text fields need a local menu. The remote desktop handles its own clicks.
	if !e.Editable {
		e.PreventDefault()
		return
	}
	for _, item := range e.Menu.Items() {
		switch item.ID {
		case mygo.ContextMenuUndo, mygo.ContextMenuRedo, mygo.ContextMenuCut, mygo.ContextMenuCopy,
			mygo.ContextMenuPaste, mygo.ContextMenuPasteAndMatchStyle, mygo.ContextMenuDelete, mygo.ContextMenuSelectAll:
			continue
		}
		item.SetVisible(false)
	}
}

func (m *Manager) openViewerTab(server Server, launch *jumpServerLaunch) error {
	for i, tab := range m.tabs {
		if tab.serverID == server.ID {
			tab.title = server.Name
			m.selected = i
			m.window.Invalidate()
			return nil
		}
	}
	view, err := m.window.NewWebView(mygo.WebViewOptions{BackgroundColor: "#e5e7eb"})
	if err != nil {
		return err
	}
	page := view.Page()
	page.OnContextMenu(filterViewerContextMenu)
	m.viewer.mu.Lock()
	m.viewer.sessions[page] = &viewerSession{launch: launch, desktop: &Desktop{}, server: server, store: m.store}
	m.viewer.mu.Unlock()
	if err := page.LoadURL("/viewer.html"); err != nil {
		m.viewer.detach(page)
		view.Destroy()
		return err
	}
	m.tabs = append(m.tabs, &workspaceTab{id: rand.Text(), serverID: server.ID, title: server.Name, view: view})
	m.selected = len(m.tabs) - 1
	m.window.Invalidate()
	return nil
}

func (m *Manager) CloseCurrentTab(ctx context.Context) {
	page := mygo.CallerPage(ctx)
	mygo.RunOnMain(func() {
		for i, tab := range m.tabs {
			if i > 0 && tab.view.Page() == page {
				m.closeTab(i)
				return
			}
		}
	})
}

func (m *Manager) closeTab(i int) {
	if i <= 0 || i >= len(m.tabs) || !m.confirmClose(m.tabs[i], mygo.Dialog.Message) {
		return
	}
	view := m.tabs[i].view
	m.viewer.detach(view.Page())
	m.tabs = slices.Delete(m.tabs, i, i+1)
	if i < m.selected || m.selected == len(m.tabs) {
		m.selected--
	}
	view.Destroy()
	m.syncLibraryBar()
	m.window.Invalidate()
}

func (tab *workspaceTab) signalColor() string {
	if !tab.online {
		return "#59676a"
	}
	switch tab.signal {
	case 1:
		return "#b23d38"
	case 2:
		return "#90651e"
	default:
		return "#117863"
	}
}

// The library owns its whole title bar so its search field and the open
// desktops share a row. Desktop pages keep the native tab strip.
func (m *Manager) syncLibraryBar() {
	if len(m.tabs) == 0 || m.selected != 0 {
		return
	}
	libraryTitleBar.EmitPage(m.tabs[0].view.Page(), m.libraryHeader(m.window.IsFullScreen()))
}

func (m *Manager) libraryHeader(fullScreen bool) libraryHeader {
	header := libraryHeader{Insets: m.libraryBar, FullScreen: fullScreen, Tabs: make([]libraryTab, 0, len(m.tabs)-1)}
	for _, tab := range m.tabs[1:] {
		header.Tabs = append(header.Tabs, libraryTab{
			ID: tab.id, Title: tab.title, Online: tab.online, Color: tab.signalColor(),
		})
	}
	return header
}

func (m *Manager) LibraryTabAction(ctx context.Context, id, action string, x float32) {
	page := mygo.CallerPage(ctx)
	mygo.RunOnMain(func() {
		if ctx.Err() != nil || len(m.tabs) == 0 || m.selected != 0 || m.tabs[0].view.Page() != page {
			return
		}
		// A dialog or another close may have changed the tab order during IPC.
		for i, tab := range m.tabs {
			if i == 0 || tab.id != id {
				continue
			}
			switch action {
			case "close":
				m.closeTab(i)
			case "select", "network":
				m.selected = i
				if action == "network" && tab.online {
					networkStatus.EmitPage(tab.view.Page(), x)
				}
				m.window.Invalidate()
			}
			return
		}
	})
}

func (m *Manager) drawTab(c *ui.Context, tabs ui.TabsParts, i int, item *workspaceTab) bool {
	name := item.title
	if i == 0 {
		name = m.libraryLabel
	}
	active := i == m.selected
	ink := ui.Hex("#59676a")
	primary := ui.Hex("#117863")
	closed := false
	group := ui.Row(c.Key(item.serverID)).Height(30).Padding(0, 4).Radius(6).AlignItems(ui.Center)
	if active {
		ink = ui.Hex("#233132")
		group.Background(ui.Hex("#ffffff"))
		if m.viewer.front != item.view.Page() {
			group.ScrollIntoView()
		}
	} else if group.Hovered() {
		group.Background(ui.Hex("#f1f4f4"))
	}
	group.Children(func() {
		if i > 0 {
			icon := ui.ButtonBase(c.Key("network")).Width(30).Height(30).Radius(6).FocusRingColor(primary).FocusRingOffset(1).
				Label(m.networkLabel + " · " + name).Tooltip(m.networkLabel).Disabled(!item.online)
			if icon.Hovered() || icon.FocusVisible() {
				icon.Background(ui.Hex("#e5f0ee"))
			}
			icon.Children(func() { ui.Icon(c, desktopIcon).Width(16).Height(16).TextColor(ui.Hex(item.signalColor())) })
			if icon.Clicked() {
				m.selected = i
				bounds := icon.Bounds()
				networkStatus.EmitPage(item.view.Page(), bounds.X+bounds.W/2)
			}
		}
		tab := tabs.Tab(i).Height(30).Padding(0, 4).Gap(8).AlignItems(ui.Center).Label(name).Tooltip(name).
			FocusRingColor(primary).FocusRingOffset(1)
		tab.Children(func() {
			if i == 0 {
				ui.Icon(c, libraryIcon).Width(16).Height(16).TextColor(ink)
			}
			ui.Text(c, name).FontSize(13).FontWeight(500).TextColor(ink).MaxWidth(180).SingleLine()
		})
		if i == 0 {
			return
		}
		action := m.closeLabel + " " + name
		close := ui.ButtonBase(c.Key("close")).Width(30).Height(30).Radius(6).Label(action).Tooltip(action).
			FocusRingColor(primary).FocusRingOffset(1)
		if close.Hovered() || close.FocusVisible() {
			close.Background(ui.Hex("#dce3e2"))
		}
		close.Children(func() {
			glyph := ui.Icon(c, closeIcon).Width(16).Height(16).TextColor(ui.Hex("#59676a"))
			if !active && !group.Hovered() && !close.Hovered() && !close.Focused() {
				glyph.Opacity(0)
			}
		})
		closed = close.Clicked()
	})
	return closed
}

func (m *Manager) drawTabFiles(c *ui.Context) {
	tab := m.selectedDesktop()
	if tab == nil || !tab.filesAvailable {
		return
	}
	primary := ui.Hex("#117863")
	ink := ui.Hex("#233132")
	button := ui.ButtonBase(c.Key("files")).Height(30).Margin(0, 0, 0, 8).Padding(0, 8).Radius(6).
		AlignItems(ui.Center).Gap(8).Label(m.filesLabel).Expanded(tab.filesOpen).FocusRingColor(primary).FocusRingOffset(1)
	if tab.filesOpen {
		button.Background(ui.Hex("#e5f0ee"))
		ink = primary
	} else if button.Hovered() || button.FocusVisible() {
		button.Background(ui.Hex("#f1f4f4"))
	}
	button.Children(func() {
		ui.Icon(c, filesIcon).Width(16).Height(16).TextColor(primary)
		ui.Text(c, m.filesLabel).FontSize(13).FontWeight(500).TextColor(ink).SingleLine()
		if tab.transferring {
			ui.Box(c).Width(6).Height(6).Radius(3).Background(primary)
		}
	})
	if button.Clicked() {
		toggleFiles.EmitPage(tab.view.Page(), true)
	}
}

func (m *Manager) drawFullScreenExit(c *ui.Context) {
	label := "退出全屏"
	if m.locale == "en" {
		label = "Exit full screen"
	}
	button := ui.ButtonBase(c.Key("full-screen")).Height(30).Margin(0, 0, 0, 8).Padding(0, 8).Radius(6).
		AlignItems(ui.Center).Gap(8).Label(label).FocusRingColor(ui.Hex("#117863")).FocusRingOffset(1)
	if button.Hovered() || button.FocusVisible() {
		button.Background(ui.Hex("#f1f4f4"))
	}
	button.Children(func() {
		ink := ui.Hex("#233132")
		ui.Icon(c, exitFullScreenIcon).Width(16).Height(16).TextColor(ink)
		ui.Text(c, label).FontSize(13).FontWeight(500).TextColor(ink).SingleLine()
	})
	if button.Clicked() {
		m.window.SetFullScreen(false)
	}
}

func (m *Manager) drawTabBar(c *ui.Context, bar ui.TitleBar, fullScreen bool) {
	toClose := -1
	ui.Row(c).Height(tabBarHeight).Shrink(0).Padding(0, bar.Right+8, 0, bar.Left+8).
		AlignItems(ui.Center).Background(ui.Hex("#ecf0f0")).DragWindow().Children(func() {
		ui.ScrollHorizontal(c).Grow(1).Height(36).AlignItems(ui.Center).Children(func() {
			tabs := ui.TabsBase(c, &m.selected, len(m.tabs))
			tabs.List.Gap(8).Children(func() {
				for i, item := range m.tabs {
					if m.drawTab(c, tabs, i, item) {
						toClose = i
					}
				}
			})
		})
		if fullScreen {
			m.drawFullScreenExit(c)
		} else {
			m.drawTabFiles(c)
		}
	})
	if toClose != -1 {
		m.closeTab(toClose)
	}
}

func (m *Manager) selectedDesktop() *workspaceTab {
	if m.selected <= 0 || m.selected >= len(m.tabs) || !m.tabs[m.selected].online {
		return nil
	}
	return m.tabs[m.selected]
}

func (m *Manager) nativeTabBarVisible(fullScreen bool) bool {
	return m.selected > 0 && (!fullScreen || m.selectedDesktop() == nil)
}

func (m *Manager) setFront(page *mygo.Page) {
	previous := m.viewer.front
	if previous == page {
		return
	}
	m.viewer.mu.Lock()
	m.viewer.front = page
	m.viewer.mu.Unlock()
	if previous != nil {
		networkStatus.EmitPage(previous, -1)
		desktopForeground.EmitPage(previous, false)
	}
	if page == nil {
		return
	}
	if m.selected == 0 {
		m.syncLibraryBar()
		libraryShown.EmitPage(page, true)
	} else {
		desktopForeground.EmitPage(page, true)
	}
}

func (m *Manager) drawWorkspace(c *ui.Context) {
	if len(m.tabs) == 0 {
		return
	}
	ui.Column(c).Fill().AlignItems(ui.Stretch).Children(func() {
		bar := c.TitleBar()
		fullScreen := m.window.IsFullScreen()
		if m.nativeTabBarVisible(fullScreen) {
			m.drawTabBar(c, bar, fullScreen)
		}
		if m.libraryBar != bar {
			m.libraryBar = bar
			m.syncLibraryBar()
		}
		current := m.tabs[m.selected].view
		m.setFront(current.Page())
		ui.WebView(c, current).Grow(1)
	})
}
