package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"unicode/utf8"
)

type unlockSettings struct {
	Account     string `json:"account"`
	Auto        bool   `json:"auto"`
	Lock        bool   `json:"lock"`
	Fingerprint string `json:"fingerprint"`
	Revision    string `json:"revision"`
}

// Derive a separate Keychain item from immutable target data. Copying or
// editing a revision in connections.json cannot retarget a saved secret.
func (u unlockSettings) ref(id string, profile Profile) string {
	if u.Revision == "" {
		return ""
	}
	p := profile.withDefaults()
	fields, _ := json.Marshal([]string{u.Revision, id, u.Account, u.Fingerprint,
		p.Transport, p.Host, strconv.Itoa(p.Port), p.User, p.Jump, p.Identity, p.KnownHosts,
		p.HostKeyAlias, p.VNCHost, strconv.Itoa(p.VNCPort), p.VNCUsername})
	return fmt.Sprintf("unlock-%x", sha256.Sum256(fields))
}

func (lib *Library) removeUnlock(server Server) string {
	current := lib.unlocks[server.ID]
	delete(lib.unlocks, server.ID)
	return current.ref(server.ID, server.Profile)
}

func (s *libraryStore) unlockAvailable() bool { return s.unlocks != nil }

func (s *libraryStore) cleanupUnlock(ref string) {
	if ref != "" && s.unlockAvailable() {
		if err := s.unlocks.Delete(ref); err != nil {
			log.Printf("清理旧解锁密码失败: %v", err)
		}
	}
}

func (lib *Library) unlockTarget(id string, p Profile, fingerprint string) bool {
	p = p.withDefaults()
	if id == "" || p.Transport != "subsystem" || p.launchKey != nil || fingerprint == "" {
		return false
	}
	for _, server := range lib.Servers {
		if server.ID == id {
			return !server.FromJumpServer && !server.FromJumpServerFile && sameCredentialTarget(server.Profile.withDefaults(), p)
		}
	}
	return false
}

// Status polling must never touch the OS password store or prompt for access.
func (s *libraryStore) unlockSettings(id string, p Profile, fingerprint string) (unlockSettings, error) {
	lib, err := s.read()
	if err != nil {
		return unlockSettings{}, err
	}
	current := lib.unlocks[id]
	if !lib.unlockTarget(id, p, fingerprint) || current.Fingerprint != fingerprint || current.Account == "" {
		return unlockSettings{}, nil
	}
	return current, nil
}

func (s *libraryStore) unlockPassword(id string, p Profile, fingerprint string, settings unlockSettings) ([]byte, error) {
	current, err := s.unlockSettings(id, p, fingerprint)
	if err != nil {
		return nil, err
	}
	if !s.unlockAvailable() || current.Account == "" || current.Revision == "" || current != settings {
		return nil, errPasswordNotFound
	}
	secret, err := s.unlocks.Get(current.ref(id, p))
	if err != nil {
		return nil, err
	}
	// A system prompt may have left the record open for editing in another tab.
	latest, err := s.unlockSettings(id, p, fingerprint)
	if err != nil {
		return nil, err
	}
	if latest != current || secret.Unlock == "" {
		return nil, errPasswordNotFound
	}
	return []byte(secret.Unlock), nil
}

func (s *libraryStore) saveUnlock(id string, p Profile, fingerprint, account, password string, auto, lock bool) (unlockSettings, error) {
	account = strings.TrimSpace(account)
	if !s.unlockAvailable() || !utf8.ValidString(password) || strings.ContainsRune(password, 0) || account == "" && password != "" {
		return unlockSettings{}, errors.New("无法保存 Windows 解锁密码")
	}
	var next unlockSettings
	var oldRef, newRef string
	_, err := s.update(func(lib *Library) error {
		if !lib.unlockTarget(id, p, fingerprint) {
			return errors.New("解锁目标已变更")
		}
		previous := lib.unlocks[id]
		oldRef = previous.ref(id, p)
		if account == "" {
			delete(lib.unlocks, id)
			return nil
		}
		next = unlockSettings{Account: account, Auto: auto, Lock: lock, Fingerprint: fingerprint}
		if password == "" {
			// Lock-on-disconnect can be selected before the first password.
			// Only reuse credentials for the same verified account and host.
			if previous.Fingerprint == fingerprint && previous.Account == account {
				next.Revision = previous.Revision
				oldRef = ""
			} else if previous.Revision != "" {
				return errPasswordNotFound
			}
			if auto && next.Revision == "" {
				return errPasswordNotFound
			}
		} else {
			next.Revision = rand.Text()
			ref := next.ref(id, p)
			if err := s.unlocks.Set(ref, savedPasswords{Unlock: password}); err != nil {
				return err
			}
			newRef = ref
		}
		if lib.unlocks == nil {
			lib.unlocks = make(map[string]unlockSettings)
		}
		lib.unlocks[id] = next
		return nil
	})
	if err != nil {
		s.cleanupUnlock(newRef)
		return unlockSettings{}, err
	}
	s.cleanupUnlock(oldRef)
	return next, nil
}
