package main

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type Manager struct {
	store          *libraryStore
	viewer         *Viewer
	managed        bool
	window         *mygo.Window // The workspace and its tabs belong to the UI thread.
	tabs           []*workspaceTab
	selected       int
	confirmExit    bool
	confirmingExit bool
	locale         string
	libraryBar     ui.TitleBar
	libraryLabel   string
	closeLabel     string
	networkLabel   string
	filesLabel     string
	importsMu      sync.Mutex
	pendingImports []string
}

func (m *Manager) Library() (Library, error)                   { return m.store.read() }
func (*Manager) Defaults() Profile                             { return defaultProfile() }
func (m *Manager) SaveServer(s Server) (Library, error)        { return m.store.saveServer(s) }
func (m *Manager) DeleteServer(id string) (Library, error)     { return m.store.deleteServers(id) }
func (m *Manager) DeleteServers(ids []string) (Library, error) { return m.store.deleteServers(ids...) }
func (m *Manager) SaveFolder(f Folder) (Library, error)        { return m.store.saveFolder(f) }
func (m *Manager) DeleteFolder(id string) (Library, error)     { return m.store.deleteFolder(id) }
func (m *Manager) Favorite(id string, favorite bool) (Library, error) {
	return m.store.favorite(id, favorite)
}

// ShowSelectionMenu reports the chosen action. The page owns the selection and confirmation.
func (m *Manager) ShowSelectionMenu(ctx context.Context, x, y int, deleteLabel string) bool {
	win := mygo.CallerWindow(ctx)
	if win == nil {
		return false
	}
	chosen := false
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: deleteLabel, Click: func(*mygo.MenuItem, *mygo.Window) { chosen = true }},
	})
	// The library now includes the title bar in its own viewport.
	mygo.RunOnMain(func() { menu.PopupAt(win, x, y) })
	return chosen
}

func (*Manager) ChooseIdentity(ctx context.Context) (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: mygo.CallerWindow(ctx), Title: "选择 SSH 私钥文件", ShowHiddenFiles: true,
	})
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

func (m *Manager) OpenServer(ctx context.Context, id string) error {
	var server Server
	_, err := m.store.update(func(lib *Library) error {
		for i := range lib.Servers {
			if lib.Servers[i].ID == id {
				lib.Servers[i].LastOpened = time.Now().UnixMilli()
				server = lib.Servers[i]
				return nil
			}
		}
		return errors.New("连接已被删除")
	})
	if err != nil {
		return err
	}
	mygo.RunOnMain(func() {
		if caller := mygo.CallerPage(ctx); len(m.tabs) == 0 || caller != m.tabs[0].view.Page() || ctx.Err() != nil {
			err = errors.New("桌面窗口已关闭")
			return
		}
		err = m.openTab(server)
	})
	return err
}

type viewerSession struct {
	launch  *jumpServerLaunch
	desktop *Desktop
	server  Server
	store   *libraryStore
}

type Viewer struct {
	mu             sync.RWMutex
	closing        sync.WaitGroup
	sessions       map[*mygo.Page]*viewerSession
	front          *mygo.Page           // Written on the UI thread under mu; background readers take mu.
	clipboardGuard unlockClipboardGuard // Only used on the UI thread.
}

func (v *Viewer) caller(ctx context.Context) (*viewerSession, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	state := v.sessions[mygo.CallerPage(ctx)]
	if state == nil {
		return nil, errors.New("桌面窗口已关闭")
	}
	return state, nil
}

func (v *Viewer) Defaults(ctx context.Context) (Server, error) {
	state, err := v.caller(ctx)
	if err != nil {
		return Server{}, err
	}
	// noVNC can still be awaiting codec detection at DOMContentLoaded.
	// Defaults runs after the page subscribes to window state changes.
	page := mygo.CallerPage(ctx)
	mygo.RunOnMain(func() {
		desktopForeground.EmitPage(page, v.front == page)
		if win := mygo.CallerWindow(ctx); win != nil {
			desktopFullScreen.EmitPage(page, win.IsFullScreen())
		}
	})
	if state.launch != nil {
		return state.server, nil
	}
	lib, err := state.store.read()
	if err != nil {
		return Server{}, err
	}
	for _, server := range lib.Servers {
		if server.ID == state.server.ID {
			return server, nil
		}
	}
	return Server{}, errors.New("连接已被删除")
}

func (v *Viewer) SaveProfile(ctx context.Context, p Profile) (Server, error) {
	state, err := v.caller(ctx)
	if err != nil {
		return Server{}, err
	}
	if state.launch != nil {
		return Server{}, errors.New("请在 JumpServer 中管理此连接")
	}
	return state.store.saveConnectionProfile(state.server.ID, p)
}

// Reconnect never replays a JumpServer grant or a one-time trust decision.
// Classify dial failures here, before IPC turns them into localized strings.
func (v *Viewer) Reconnect(ctx context.Context, p Profile) (Connection, error) {
	state, err := v.caller(ctx)
	if err != nil {
		return Connection{}, err
	}
	if state.launch != nil {
		return Connection{}, errors.New("请从 JumpServer 重新连接")
	}
	p.TrustHost, p.TrustHostKey = "", ""
	c, err := v.connect(ctx, p)
	if c.ID != "" {
		if s, e := state.desktop.sessionByID(c.ID); e == nil && s.unlock != nil {
			s.unlock.autoConsumed.Store(true)
		}
	}
	if isNetworkError(err) || errors.Is(err, io.EOF) {
		return Connection{Retryable: true}, nil
	}
	return c, viewerError(err)
}

func (v *Viewer) Connect(ctx context.Context, p Profile) (Connection, error) {
	c, err := v.connect(ctx, p)
	return c, viewerError(err)
}

var confirmationStatus = mygo.NewEvent[string]("svnc-confirmation")

func (v *Viewer) connect(ctx context.Context, p Profile) (Connection, error) {
	page := mygo.CallerPage(ctx)
	notify := func(status string) {
		if page != nil {
			confirmationStatus.EmitPage(page, status)
		}
	}
	state, err := v.caller(ctx)
	if err != nil {
		return Connection{}, err
	}
	if state.launch != nil {
		c, err := state.desktop.connect(state.launch.profile, notify)
		if _, closed := v.caller(ctx); closed != nil {
			state.desktop.Disconnect()
			return Connection{}, closed
		}
		return c, err
	}
	wantedPassword, wantedSSH := p.StoredPassword, p.StoredSSHPassword
	p, err = state.store.resolvePasswords(state.server.ID, p)
	if err != nil {
		return Connection{}, err
	}
	var missing []string
	if p.Transport == "forward" && wantedPassword && !p.StoredPassword && p.VNCPassword == "" {
		missing = append(missing, "vncPassword")
	}
	if wantedSSH && !p.StoredSSHPassword && p.SSHPassword == "" {
		missing = append(missing, "sshPassword")
	}
	if len(missing) != 0 {
		return Connection{Auth: &AuthChallenge{Fields: missing, Message: "未找到保存的密码，请重新填写"}}, nil
	}
	connection, err := state.desktop.connect(p, notify)
	if _, closed := v.caller(ctx); closed != nil {
		state.desktop.Disconnect()
		return Connection{}, closed
	}
	return connection, err
}

// Remember only the path for the same saved SSH endpoint. Another window may
// have edited the profile while this connection was authenticating.
func (v *Viewer) RememberIdentity(ctx context.Context, target Profile, previous string) (*Profile, error) {
	state, err := v.caller(ctx)
	if err != nil {
		return nil, err
	}
	if state.launch != nil {
		return nil, errors.New("请从 JumpServer 重新连接")
	}
	return state.store.rememberIdentity(state.server.ID, target, previous)
}

func (v *Viewer) Disconnect(ctx context.Context) (bool, error) {
	state, err := v.caller(ctx)
	if err != nil {
		return false, err
	}
	networkLost, code := state.desktop.finishSession()
	if code != "" {
		return false, errors.New(code)
	}
	return networkLost && state.launch == nil, nil
}

func (d *Desktop) sessionByID(id string) (*session, error) {
	s, err := d.active()
	if err != nil || s.id != id {
		return nil, errors.New("原桌面连接已关闭")
	}
	return s, nil
}

func (v *Viewer) callerSession(ctx context.Context, id string) (*session, error) {
	state, err := v.caller(ctx)
	if err != nil {
		return nil, err
	}
	return state.desktop.sessionByID(id)
}

func (v *Viewer) Performance(ctx context.Context, id string) (Performance, error) {
	state, err := v.caller(ctx)
	if err != nil {
		return Performance{}, err
	}
	return state.desktop.Performance(id)
}

func (v *Viewer) OpenFiles(ctx context.Context, id string) (FileService, error) {
	s, err := v.callerSession(ctx, id)
	if err != nil {
		return FileService{}, err
	}
	return s.openFiles(ctx), nil
}

func (v *Viewer) List(ctx context.Context, dir string) ([]FileEntry, error) {
	state, err := v.caller(ctx)
	if err != nil {
		return nil, err
	}
	return state.desktop.List(dir)
}
func (v *Viewer) Mkdir(ctx context.Context, dir, name string) error {
	state, err := v.caller(ctx)
	if err != nil {
		return err
	}
	return state.desktop.Mkdir(dir, name)
}
func (v *Viewer) UploadDialog(ctx context.Context, dir, locale string) (TransferResult, error) {
	state, err := v.caller(ctx)
	if err != nil {
		return TransferResult{}, err
	}
	return state.desktop.uploadDialog(ctx, dir, locale, false)
}
func (v *Viewer) UploadFolder(ctx context.Context, dir, locale string) (TransferResult, error) {
	state, err := v.caller(ctx)
	if err != nil {
		return TransferResult{}, err
	}
	return state.desktop.uploadDialog(ctx, dir, locale, true)
}
func (v *Viewer) UploadDrop(ctx context.Context, paths []string, dir, locale string) (TransferResult, error) {
	state, err := v.caller(ctx)
	if err != nil {
		return TransferResult{}, err
	}
	return state.desktop.UploadDrop(ctx, paths, dir, locale)
}

func (v *Viewer) CancelTransfer(ctx context.Context, id string) error {
	state, err := v.caller(ctx)
	if err != nil {
		return err
	}
	s, err := state.desktop.fileSession()
	if err != nil {
		return err
	}
	s.cancelTransfer(id)
	return nil
}

func (v *Viewer) Download(ctx context.Context, paths []string, locale string) (TransferResult, error) {
	state, err := v.caller(ctx)
	if err != nil {
		return TransferResult{}, err
	}
	return state.desktop.Download(ctx, paths, locale)
}

func (v *Viewer) RetryTransfer(ctx context.Context, id, locale string) (TransferResult, error) {
	state, err := v.caller(ctx)
	if err != nil {
		return TransferResult{}, err
	}
	s, err := state.desktop.fileSession()
	if err != nil {
		return TransferResult{}, err
	}
	return transferFiles(ctx, s, nil, id, locale)
}

func (v *Viewer) detach(page *mygo.Page) {
	v.mu.Lock()
	state := v.sessions[page]
	delete(v.sessions, page)
	v.mu.Unlock()
	if state != nil {
		// A dial in progress can finish after its tab has gone.
		v.closing.Go(func() {
			if state.launch == nil {
				if s, err := state.desktop.active(); err == nil {
					s.lockBeforeClose()
				}
			}
			state.desktop.Disconnect()
		})
	}
}
