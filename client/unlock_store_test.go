package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"testing"
)

const testUnlockKey = "SHA256:test-host"

func savedUnlockFixture(t *testing.T) (*libraryStore, Server, unlockSettings) {
	t.Helper()
	s := testLibrary(t)
	s.unlocks = s.passwords
	p := defaultProfile()
	p.Host, p.SSHPassword, p.StoredSSHPassword = "test.invalid", "access-only", true
	lib, err := s.saveServer(Server{Name: "test", Profile: p})
	if err != nil {
		t.Fatal(err)
	}
	server := lib.Servers[0]
	u, err := s.saveUnlock(server.ID, server.Profile, testUnlockKey, "test-user", " unlock-only ", false, false)
	if err != nil || u.Revision == "" || u.Auto || u.Lock {
		t.Fatalf("save unlock: %v", err)
	}
	return s, server, u
}

func TestUnlockStoreLifecycle(t *testing.T) {
	s, server, u := savedUnlockFixture(t)
	id, p := server.ID, server.Profile
	mem := s.unlocks.(*memoryPasswordStore)
	if len(mem.values) != 2 || mem.values[p.PasswordRef].SSH != "access-only" {
		t.Fatal("unlock and connection credentials must be independent")
	}
	disk, err := os.ReadFile(s.filename)
	if err != nil || bytes.Contains(disk, []byte("unlock-only")) {
		t.Fatalf("invalid connection record: %v", err)
	}
	s = &libraryStore{filename: s.filename, passwords: mem, unlocks: mem}
	lib, err := s.read()
	if err != nil {
		t.Fatal(err)
	}
	ipc, err := json.Marshal(lib)
	if err != nil {
		t.Fatal(err)
	}
	portable, err := encodeConnectionFile(lib.Servers[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{u.Account, u.Revision, u.Fingerprint, "unlock-only"} {
		if bytes.Contains(ipc, []byte(field)) || bytes.Contains(portable, []byte(field)) {
			t.Fatal("private unlock settings leaked to IPC or connection export")
		}
	}
	server.Name = "renamed"
	server.Profile.SSHPassword = "updated-access"
	if _, err := s.saveServer(server); err != nil {
		t.Fatal(err)
	}
	mem.failSet = true
	updated, err := s.saveUnlock(id, p, testUnlockKey, u.Account, "", true, true)
	if err != nil || updated.Revision != u.Revision || !updated.Auto || !updated.Lock {
		t.Fatalf("toggle-only edit rewrote the password: %v", err)
	}
	if _, err := s.unlockPassword(id, p, testUnlockKey, u); !errors.Is(err, errPasswordNotFound) {
		t.Fatal("stale settings accepted")
	}
	secret, err := s.unlockPassword(id, p, testUnlockKey, updated)
	if err != nil || string(secret) != " unlock-only " {
		t.Fatalf("stored secret did not round-trip: %v", err)
	}
	mem.failSet = false
	replaced, err := s.saveUnlock(id, p, testUnlockKey, u.Account, "replacement", false, true)
	if err != nil || replaced.Revision == u.Revision || len(mem.values) != 2 {
		t.Fatalf("password replacement failed: %v", err)
	}
	empty, err := s.saveUnlock(id, p, testUnlockKey, "", "", false, false)
	if err != nil || empty != (unlockSettings{}) || len(mem.values) != 1 {
		t.Fatalf("clear unlock: %v", err)
	}
	resolved, err := s.resolvePasswords(id, p)
	if err != nil || resolved.SSHPassword != "updated-access" {
		t.Fatal("removing unlock affected the connection password")
	}
}

func TestUnlockStoreScope(t *testing.T) {
	s, server, u := savedUnlockFixture(t)
	id, p := server.ID, server.Profile
	for _, edit := range []func(*Profile){
		func(p *Profile) { p.Host = "other.invalid" },
		func(p *Profile) { p.Jump = "jump" },
		func(p *Profile) { p.User = "other" },
		func(p *Profile) { p.Transport = "vnc" },
	} {
		other := p
		edit(&other)
		if _, err := s.unlockPassword(id, other, testUnlockKey, u); err == nil {
			t.Fatal("credential released to another endpoint")
		}
		if _, err := s.saveUnlock(id, other, testUnlockKey, "test-user", "other", true, true); err == nil {
			t.Fatal("stale session replaced saved unlock")
		}
	}
	for _, key := range []string{"", "SHA256:another-host"} {
		if st, err := s.unlockSettings(id, p, key); err != nil || st != (unlockSettings{}) {
			t.Fatal("unlock metadata exposed to unrecognized host")
		}
		if _, err := s.unlockPassword(id, p, key, u); err == nil {
			t.Fatal("secret released to unrecognized host")
		}
	}
	if _, err := s.saveUnlock(id, p, testUnlockKey, "another-user", "", false, false); err == nil {
		t.Fatal("account change reused password")
	}
	if _, err := s.update(func(lib *Library) error {
		// Even an externally copied local revision must not work on a new record.
		other := server
		other.ID = "other"
		lib.Servers = append(lib.Servers, other)
		lib.unlocks[other.ID] = u
		lib.Servers[0].FromJumpServerFile = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.unlockPassword("other", p, testUnlockKey, u); err == nil {
		t.Fatal("copied revision released a credential")
	}
	if _, err := s.unlockPassword(id, p, testUnlockKey, u); err == nil {
		t.Fatal("credential available to JumpServer")
	}
}

func TestUnlockStoreCleanup(t *testing.T) {
	for _, action := range []string{"edit", "identity", "delete"} {
		t.Run(action, func(t *testing.T) {
			s, server, u := savedUnlockFixture(t)
			ref := u.ref(server.ID, server.Profile)
			var err error
			switch action {
			case "edit":
				server.Profile.Host = "other.invalid"
				_, err = s.saveConnectionProfile(server.ID, server.Profile)
			case "identity":
				server.Profile.Identity = "new-key"
				_, err = s.rememberIdentity(server.ID, server.Profile, "")
			case "delete":
				if _, err := s.deleteServers(server.ID, "missing"); err == nil {
					t.Fatal("stale delete succeeded")
				}
				if _, err := s.unlocks.Get(ref); err != nil {
					t.Fatal("failed delete removed credential")
				}
				_, err = s.deleteServers(server.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.unlocks.Get(ref); !errors.Is(err, errPasswordNotFound) {
				t.Fatal("orphaned credential")
			}
			if lib, err := s.read(); err != nil || len(lib.unlocks) != 0 {
				t.Fatal("orphaned settings")
			}
		})
	}
}

func TestUnlockStoreFailedWrite(t *testing.T) {
	s, server, u := savedUnlockFixture(t)
	mem := s.unlocks.(*memoryPasswordStore)
	before, err := os.ReadFile(s.filename)
	if err != nil {
		t.Fatal(err)
	}
	mem.failSet = true
	for _, unavailable := range []passwordStore{nil, mem} {
		s.unlocks = unavailable
		if _, err := s.saveUnlock(server.ID, server.Profile, testUnlockKey, u.Account, "replacement", true, true); err == nil {
			t.Fatal("unavailable system store reported success")
		}
		if after, err := os.ReadFile(s.filename); err != nil || !bytes.Equal(before, after) {
			t.Fatal("changed connection file without a secure password store")
		}
	}
	mem.failSet = false
	mem.beforeSet = func() {
		if err := os.Rename(s.filename, s.filename+".old"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(s.filename, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.saveUnlock(server.ID, server.Profile, testUnlockKey, u.Account, "different", true, true); err == nil {
		t.Fatal("failed write reported as saved")
	}
	if len(mem.values) != 2 || mem.values[u.ref(server.ID, server.Profile)].Unlock != " unlock-only " {
		t.Fatal("failed write leaked the new secret or removed the previous one")
	}
}

func TestUnlockSystemPasswordStore(t *testing.T) {
	if os.Getenv("SVNC_TEST_KEYCHAIN") != "1" {
		t.Skip("requires a user session with an unlocked system password store")
	}
	store := newUnlockPasswordStore()
	if store == nil {
		t.Skip("system password store unavailable")
	}
	ref := "unlock-" + rand.Text()
	test := " fixture\n中文 ' $! "
	if err := store.Set(ref, savedPasswords{Unlock: test}); err != nil {
		t.Fatal(err)
	}
	secret, err := store.Get(ref)
	if err != nil || secret.Unlock != test || secret.SSH != "" || secret.VNC != "" {
		t.Errorf("unlock credential did not round-trip: %v", err)
	}
	if err := store.Delete(ref); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ref); err == nil {
		t.Fatal("test credential still present after deletion")
	}
}
