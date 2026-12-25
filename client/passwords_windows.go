package main

import (
	"encoding/json"
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	credAdvapi = windows.NewLazySystemDLL("advapi32.dll")
	credRead   = credAdvapi.NewProc("CredReadW")
	credWrite  = credAdvapi.NewProc("CredWriteW")
	credDelete = credAdvapi.NewProc("CredDeleteW")
	credFree   = credAdvapi.NewProc("CredFree")
)

const (
	credentialGeneric   = 1
	persistLocalMachine = 2
	maxCredentialBlob   = 5 * 512
)

// CREDENTIALW as defined in wincred.h. The generic blob is opaque UTF-8.
type winCredential struct {
	flags, kind         uint32
	target, comment     *uint16
	lastWritten         windows.Filetime
	size                uint32
	blob                *byte
	persist, attributes uint32
	attributeData       unsafe.Pointer
	alias, user         *uint16
}

type windowsPasswordStore struct{ unlock bool }

func newPasswordStore() passwordStore       { return windowsPasswordStore{} }
func newUnlockPasswordStore() passwordStore { return windowsPasswordStore{unlock: true} }

// Keep the original unlock target and raw password format. Connection
// references from connections.json must never address an unlock credential.
func (s windowsPasswordStore) target(ref string) (*uint16, error) {
	if s.unlock {
		return windows.UTF16PtrFromString("JumpVNC/" + ref)
	}
	return windows.UTF16PtrFromString("JumpVNC/connection/" + ref)
}

func (s windowsPasswordStore) Get(ref string) (savedPasswords, error) {
	target, err := s.target(ref)
	if err != nil {
		return savedPasswords{}, errPasswordNotFound
	}
	var result *winCredential
	ok, _, err := credRead.Call(uintptr(unsafe.Pointer(target)), credentialGeneric, 0, uintptr(unsafe.Pointer(&result)))
	if ok == 0 {
		if err == windows.ERROR_NOT_FOUND {
			return savedPasswords{}, errPasswordNotFound
		}
		return savedPasswords{}, errPasswordStoreUnavailable
	}
	defer credFree.Call(uintptr(unsafe.Pointer(result)))
	if result.size == 0 || result.size > maxCredentialBlob || result.blob == nil {
		return savedPasswords{}, errPasswordStoreUnavailable
	}
	data := unsafe.Slice(result.blob, result.size)
	defer clear(data)
	if s.unlock {
		return savedPasswords{Unlock: string(data)}, nil
	}
	var passwords savedPasswords
	if json.Unmarshal(data, &passwords) != nil || passwords.Unlock != "" || (passwords.VNC == "" && passwords.SSH == "") {
		return savedPasswords{}, errPasswordStoreUnavailable
	}
	return passwords, nil
}

func (s windowsPasswordStore) Set(ref string, passwords savedPasswords) error {
	target, err := s.target(ref)
	if err != nil {
		return err
	}
	var data []byte
	if s.unlock {
		data = []byte(passwords.Unlock)
	} else {
		if passwords.Unlock != "" || (passwords.VNC == "" && passwords.SSH == "") {
			return windows.ERROR_INVALID_PARAMETER
		}
		data, err = json.Marshal(passwords)
		if err != nil {
			return err
		}
	}
	defer clear(data)
	if len(data) == 0 || len(data) > maxCredentialBlob {
		return errors.New("密码长度超出 Windows 凭据管理器限制，请在连接时输入")
	}
	credential := winCredential{
		kind: credentialGeneric, target: target, persist: persistLocalMachine,
		blob: &data[0], size: uint32(len(data)),
	}
	ok, _, _ := credWrite.Call(uintptr(unsafe.Pointer(&credential)), 0)
	if ok == 0 {
		return errors.New("Windows 凭据管理器不可用，可暂不保存密码。")
	}
	return nil
}

func (s windowsPasswordStore) Delete(ref string) error {
	target, err := s.target(ref)
	if err != nil {
		return err
	}
	ok, _, err := credDelete.Call(uintptr(unsafe.Pointer(target)), credentialGeneric, 0)
	if ok == 0 && err != windows.ERROR_NOT_FOUND {
		return err
	}
	return nil
}
