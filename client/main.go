package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/jumpserver/jumpvnc/internal/svncpassword"
)

var transferProgress = mygo.NewEvent[Progress]("transfer-progress")

//go:embed resources/icon.png
var appIcon []byte

type Desktop struct {
	pending    sync.Mutex
	cancelDial context.CancelFunc
	mu         sync.Mutex
	current    *session
}

type Connection struct {
	ViewOnly  bool              `json:"viewOnly,omitempty"`
	Retryable bool              `json:"retryable,omitempty"`
	Auth      *AuthChallenge    `json:"auth,omitempty"`
	HostKey   *HostKeyChallenge `json:"hostKey,omitempty"`
	ID        string            `json:"id"`
	URL       string            `json:"url"`
	Password  string            `json:"password,omitempty"`
	Files     bool              `json:"files"` // SSH supports a separate SFTP attempt after RFB connects.
}

func (*Desktop) Defaults() Profile { return defaultProfile() }

func (d *Desktop) Connect(p Profile) (Connection, error) {
	return d.connect(p, nil)
}

func (d *Desktop) connect(p Profile, notify func(string)) (Connection, error) {
	p = p.withDefaults()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.current != nil && d.current.ctx.Err() == nil {
		return Connection{}, errors.New("已有连接，请先断开")
	}
	var password string
	if p.Transport == "subsystem" && p.launchKey == nil {
		if err := svncpassword.Validate([]byte(p.SSHPassword)); err != nil {
			return Connection{Auth: &AuthChallenge{Fields: []string{"sshPassword"}, Message: err.Error()}}, nil
		}
		password = svncpassword.Desktop([]byte(p.SSHPassword))
	} else {
		var err error
		password, err = p.password()
		if err != nil {
			return Connection{}, err
		}
	}
	dial, cancel := context.WithCancel(context.Background())
	d.pending.Lock()
	d.cancelDial = cancel
	d.pending.Unlock()
	s, url, err := openSessionWithConfirmation(dial, p, notify)
	d.pending.Lock()
	d.cancelDial = nil
	d.pending.Unlock()
	cancel()
	if err != nil {
		var auth *AuthChallenge
		if errors.As(err, &auth) {
			return Connection{Auth: auth}, nil
		}
		if p.launchKey == nil && (p.Transport == "forward" || p.Transport == "subsystem") && strings.Contains(err.Error(), "unable to authenticate") {
			message := "SSH 认证失败，请填写账号和密码"
			if p.Transport == "subsystem" {
				message = "SVNC-2001"
			}
			return Connection{Auth: &AuthChallenge{Fields: []string{"user", "sshPassword"}, Message: message}}, nil
		}
		var challenge *HostKeyChallenge
		if errors.As(err, &challenge) {
			return Connection{HostKey: challenge}, nil
		}
		return Connection{}, err
	}
	d.current = s
	return Connection{ID: s.id, URL: url, Password: password, Files: s.ssh != nil && !s.screenOnly.Load(), ViewOnly: s.screenOnly.Load()}, nil
}

func (d *Desktop) Disconnect() { d.disconnect() }

func (d *Desktop) disconnect() bool {
	lost, _ := d.finishSession()
	return lost
}

func (d *Desktop) finishSession() (bool, string) {
	d.pending.Lock()
	if d.cancelDial != nil {
		d.cancelDial()
	}
	d.pending.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.current == nil {
		return false, ""
	}
	s := d.current
	s.close()
	d.current = nil
	return s.networkLost, s.desktopFailure()
}

func (d *Desktop) active() (*session, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.current == nil || d.current.ctx.Err() != nil {
		return nil, errors.New("Agent 已断开")
	}
	return d.current, nil
}

func (d *Desktop) List(directory string) ([]FileEntry, error) {
	s, err := d.fileSession()
	if err != nil {
		return nil, err
	}
	return s.list(directory)
}

func (d *Desktop) Mkdir(directory, name string) error {
	s, err := d.fileSession()
	if err != nil {
		return err
	}
	if p := s.fileLocation().Permissions; p != nil && !p.Upload {
		return errors.New("无权新建文件夹")
	}
	if _, err := remotePath(directory); err != nil {
		return err
	}
	if err := fileName(name); err != nil {
		return err
	}
	return s.fileError(s.files.Mkdir(path.Join(directory, name)))
}

func (d *Desktop) uploadDialog(ctx context.Context, directory, locale string, folder bool) (TransferResult, error) {
	s, err := d.fileSession()
	if err != nil {
		return TransferResult{}, err
	}
	if p := s.fileLocation().Permissions; p != nil && !p.Upload {
		return TransferResult{}, errors.New("无权上传文件")
	}
	title := "选择上传文件"
	if locale == "en" {
		title = "Choose files to upload"
	}
	if folder {
		title = "选择上传文件夹"
		if locale == "en" {
			title = "Choose folders to upload"
		}
	}
	files, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: mygo.CallerWindow(ctx), Title: title, Multiple: true, Directory: folder,
	})
	if err != nil || len(files) == 0 {
		return TransferResult{}, err
	}
	return transferFiles(ctx, s, &transferBatch{paths: files, destination: directory, upload: true}, "", locale)
}

func (d *Desktop) UploadDrop(ctx context.Context, files []string, directory, locale string) (TransferResult, error) {
	s, err := d.fileSession()
	if err != nil {
		return TransferResult{}, err
	}
	return transferFiles(ctx, s, &transferBatch{paths: files, destination: directory, upload: true}, "", locale)
}

func transferFiles(ctx context.Context, s *session, batch *transferBatch, retryID, locale string) (TransferResult, error) {
	page := mygo.CallerPage(ctx)
	prompt := func(name string, moreFiles bool) (uploadChoice, bool, error) {
		return uploadConflictDialog(mygo.CallerWindow(ctx), locale, name, moreFiles)
	}
	return s.runTransfer(ctx, batch, retryID, prompt, func(p Progress) { transferProgress.EmitPage(page, p) })
}

func uploadConflictDialog(parent *mygo.Window, locale, name string, moreFiles bool) (uploadChoice, bool, error) {
	message := fmt.Sprintf("远程文件夹中已存在“%s”", name)
	buttons := []string{"跳过", "保留两者", "替换"}
	checkbox := "对所有冲突应用此操作"
	if locale == "en" {
		message = fmt.Sprintf("“%s” already exists in the remote folder.", name)
		buttons = []string{"Skip", "Keep Both", "Replace"}
		checkbox = "Apply this action to all conflicts"
	}
	if !moreFiles {
		checkbox = ""
	}
	answer, err := mygo.Dialog.Message(mygo.MessageOptions{
		Parent: parent, Type: mygo.MessageQuestion, Message: message, Buttons: buttons, CheckboxLabel: checkbox,
		DefaultButton: int(skipUpload), CancelButton: int(skipUpload), DestructiveButtons: []int{int(replaceFile)},
	})
	return uploadChoice(answer.Button), answer.CheckboxChecked, err
}

func (d *Desktop) Download(ctx context.Context, remotes []string, locale string) (TransferResult, error) {
	s, err := d.fileSession()
	if err != nil {
		return TransferResult{}, err
	}
	if p := s.fileLocation().Permissions; p != nil && (!p.Download || p.List != nil && !*p.List) {
		return TransferResult{}, errors.New("无权下载文件")
	}
	if len(remotes) == 0 {
		return TransferResult{}, errors.New("请选择要下载的文件")
	}
	for _, remote := range remotes {
		if _, err := remotePath(remote); err != nil || remote == "/" {
			return TransferResult{}, errors.New("请选择要下载的文件")
		}
		if err := validEntryName(path.Base(remote)); err != nil {
			return TransferResult{}, err
		}
	}
	if s.transfer.Load() != nil {
		return TransferResult{}, errors.New("另一个传输正在进行")
	}
	// A single directory needs a parent folder, just like a multi-selection.
	batch := &transferBatch{paths: remotes}
	if len(remotes) == 1 {
		info, err := s.files.Lstat(remotes[0])
		if err != nil {
			return TransferResult{}, s.fileError(err)
		}
		batch.folder = info.IsDir()
		batch.saveFile = !batch.folder
	}
	win := mygo.CallerWindow(ctx)
	if !batch.saveFile {
		title := "选择下载文件夹"
		if locale == "en" {
			title = "Choose a download folder"
		}
		folders, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: win, Title: title, Directory: true, CreateDirectories: true,
		})
		if err != nil || len(folders) == 0 {
			return TransferResult{}, err
		}
		batch.destination = folders[0]
	} else {
		title := "保存远程文件"
		if locale == "en" {
			title = "Save remote file"
		}
		batch.destination, err = mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent: win, Title: title, DefaultPath: path.Base(remotes[0]), CreateDirectories: true,
		})
	}
	if err != nil || batch.destination == "" {
		return TransferResult{}, err
	}
	return transferFiles(ctx, s, batch, "", locale)
}

func (d *Desktop) fileSession() (*session, error) {
	s, err := d.active()
	if err != nil {
		return nil, err
	}
	s.filesMu.Lock()
	err = s.fileAccessError()
	s.filesMu.Unlock()
	if err != nil {
		return nil, err
	}
	return s, nil
}

func main() {
	mygo.Theme.SetSource(mygo.ThemeLight)
	// Keep connection profiles and window state across the JumpVNC display rename.
	dataDir, err := mygo.App.Path(mygo.PathAppData)
	if err != nil {
		log.Fatal(err)
	}
	mygo.App.SetPath(mygo.PathUserData, filepath.Join(dataDir, "SSH VNC"))
	var launch *jumpServerLaunch
	if len(os.Args) == 2 && os.Args[1] == "--jumpserver" {
		launch, err = readJumpServerLaunch(os.Stdin)
		if err != nil {
			log.Fatal(err)
		}
		// A managed window has independent WebView storage and no saved asset credentials.
		dir, err := os.MkdirTemp("", "jumpvnc-session-")
		if err != nil {
			log.Fatal(err)
		}
		defer os.RemoveAll(dir)
		mygo.App.SetPath(mygo.PathUserData, dir)
	}
	if launch == nil && !mygo.App.RequestSingleInstanceLock() {
		return
	}
	viewer := &Viewer{sessions: make(map[*mygo.Page]*viewerSession)}
	manager := &Manager{viewer: viewer, confirmExit: true, managed: launch != nil}
	mygo.Bind(manager)
	mygo.Bind(viewer)
	mygo.App.OnOpenFile(manager.queueImport)
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		if e.SessionEnding {
			manager.confirmExit = false
		}
	})
	mygo.App.OnSecondInstance(func(_ []string, _ string) { mygo.App.WhenReady(manager.activateWindow) })
	mygo.App.OnActivate(func(_ bool) {
		if manager.store != nil && (manager.window == nil || manager.window.IsDestroyed()) {
			manager.showWindow()
		}
	})
	mygo.App.WhenReady(func() {
		// Also set the running icon so an older Launch Services cache cannot
		// leave the Dock showing the placeholder after an in-place rebuild.
		if err := mygo.App.Dock.SetIcon(appIcon); err != nil {
			log.Printf("设置 Dock 图标: %v", err)
		}
		dir, err := mygo.App.Path(mygo.PathUserData)
		if err != nil {
			log.Fatal(err)
		}
		manager.store = newLibraryStore(dir)
		manager.showWindow()
		if launch != nil {
			if err := manager.openViewerTab(launch.server, launch); err != nil {
				log.Fatal(err)
			}
		}
	})
	err = mygo.App.Run()
	viewer.closing.Wait()
	if err != nil {
		log.Fatal(err)
	}
}
