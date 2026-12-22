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
	mu      sync.Mutex
	current *session
}

type Connection struct {
	Auth         *AuthChallenge    `json:"auth,omitempty"`
	HostKey      *HostKeyChallenge `json:"hostKey,omitempty"`
	ID           string            `json:"id"`
	URL          string            `json:"url"`
	Password     string            `json:"password,omitempty"`
	Files        bool              `json:"files"`
	FileLocation *FileLocation     `json:"fileLocation,omitempty"`
}

func (*Desktop) Defaults() Profile { return defaultProfile() }

func (d *Desktop) Connect(p Profile) (Connection, error) {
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
	s, url, err := openSession(p)
	if err != nil {
		var auth *AuthChallenge
		if errors.As(err, &auth) {
			return Connection{Auth: auth}, nil
		}
		if p.launchKey == nil && (p.Transport == "forward" || p.Transport == "subsystem") && strings.Contains(err.Error(), "unable to authenticate") {
			return Connection{Auth: &AuthChallenge{Fields: []string{"user", "sshPassword"}, Message: "SSH 认证失败，请填写账号和密码"}}, nil
		}
		var challenge *HostKeyChallenge
		if errors.As(err, &challenge) {
			return Connection{HostKey: challenge}, nil
		}
		return Connection{}, err
	}
	d.current = s
	return Connection{ID: s.id, URL: url, Password: password, Files: s.files != nil, FileLocation: s.fileLocation}, nil
}

func (d *Desktop) Disconnect() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.current != nil {
		d.current.close()
		d.current = nil
	}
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
	if _, err := remotePath(directory); err != nil {
		return err
	}
	if err := fileName(name); err != nil {
		return err
	}
	return s.files.Mkdir(path.Join(directory, name))
}

func (d *Desktop) UploadDialog(ctx context.Context, directory, locale string) (UploadResult, error) {
	s, err := d.fileSession()
	if err != nil {
		return UploadResult{}, err
	}
	title := "选择上传文件"
	if locale == "en" {
		title = "Choose files to upload"
	}
	files, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: mygo.CallerWindow(ctx), Title: title, Multiple: true,
	})
	if err != nil || len(files) == 0 {
		return UploadResult{}, err
	}
	return uploadFiles(ctx, s, files, directory, locale)
}

func (d *Desktop) UploadDrop(ctx context.Context, files []string, directory, locale string) (UploadResult, error) {
	s, err := d.fileSession()
	if err != nil {
		return UploadResult{}, err
	}
	return uploadFiles(ctx, s, files, directory, locale)
}

func uploadFiles(ctx context.Context, s *session, files []string, directory, locale string) (UploadResult, error) {
	page := mygo.CallerPage(ctx)
	resolve := func(name string) (uploadChoice, error) {
		message := fmt.Sprintf("远程文件夹中已存在“%s”", name)
		buttons := []string{"跳过", "保留两者", "替换"}
		if locale == "en" {
			message = fmt.Sprintf("“%s” already exists in the remote folder.", name)
			buttons = []string{"Skip", "Keep Both", "Replace"}
		}
		answer, err := mygo.Dialog.Message(mygo.MessageOptions{
			Parent: mygo.CallerWindow(ctx), Type: mygo.MessageQuestion, Message: message, Buttons: buttons,
			DefaultButton: int(skipUpload), CancelButton: int(skipUpload), DestructiveButtons: []int{int(replaceFile)},
		})
		return uploadChoice(answer.Button), err
	}
	return s.uploadFiles(ctx, files, directory, resolve, func(p Progress) { transferProgress.EmitPage(page, p) })
}

func (d *Desktop) Download(ctx context.Context, remotes []string, locale string) (int, error) {
	s, err := d.fileSession()
	if err != nil {
		return 0, err
	}
	if len(remotes) == 0 {
		return 0, errors.New("请选择要下载的文件")
	}
	batch := len(remotes) > 1
	for _, remote := range remotes {
		if _, err := remotePath(remote); err != nil || remote == "/" {
			return 0, errors.New("请选择要下载的文件")
		}
		if name := path.Base(remote); batch && (!filepath.IsLocal(name) || fileName(name) != nil) {
			return 0, errors.New("文件名无效")
		}
	}
	if !s.busy.CompareAndSwap(false, true) {
		return 0, errors.New("另一个传输正在进行")
	}
	defer s.busy.Store(false)
	win := mygo.CallerWindow(ctx)
	var destination string
	if batch {
		title := "选择下载文件夹"
		if locale == "en" {
			title = "Choose a download folder"
		}
		folders, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: win, Title: title, Directory: true, CreateDirectories: true,
		})
		if err != nil || len(folders) == 0 {
			return 0, err
		}
		destination = folders[0]
	} else {
		title := "保存远程文件"
		if locale == "en" {
			title = "Save remote file"
		}
		destination, err = mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent: win, Title: title, DefaultPath: path.Base(remotes[0]), CreateDirectories: true,
		})
	}
	if err != nil || destination == "" {
		return 0, err
	}
	page := mygo.CallerPage(ctx)
	for i, remote := range remotes {
		local := destination
		if batch {
			local = filepath.Join(destination, path.Base(remote))
		}
		if err := s.download(remote, local, batch, func(p Progress) { transferProgress.EmitPage(page, p) }); err != nil {
			if batch {
				return i, fmt.Errorf("已下载 %d 项，%s: %w", i, path.Base(remote), err)
			}
			return i, err
		}
	}
	return len(remotes), nil
}

func (d *Desktop) fileSession() (*session, error) {
	s, err := d.active()
	if err != nil {
		return nil, err
	}
	if s.files == nil {
		return nil, errors.New("文件传输不可用，桌面连接不受影响")
	}
	return s, nil
}

func main() {
	configureWebKit()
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
	manager := &Manager{viewer: viewer, confirmExit: true}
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
