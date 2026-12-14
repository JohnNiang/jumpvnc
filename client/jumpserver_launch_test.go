package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestJumpServerLaunchKeepsTicketInGoAndPinsNEC(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	data := map[string]any{"id": "7acde774-c2ce-4478-a9bc-ddd953f01e51", "value": "one-time-secret", "host": "localhost", "port": 15900, "name": "Linux", "host_key": string(ssh.MarshalAuthorizedKey(key))}
	parse := func() (*jumpServerLaunch, error) {
		b, _ := json.Marshal(data)
		return readJumpServerLaunch(strings.NewReader(string(b)))
	}
	launch, err := parse()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(launch.server)
	if strings.Contains(string(b), "one-time-secret") || launch.profile.SSHPassword != "one-time-secret" || launch.profile.launchKey == nil {
		t.Fatal("invalid ticket handoff")
	}
	for field, value := range map[string]any{"id": "alice", "value": "", "host_key": "invalid", "port": 65536, "host": "-oProxyCommand"} {
		old := data[field]
		data[field] = value
		if _, err := parse(); err == nil {
			t.Errorf("accepted invalid %s", field)
		}
		data[field] = old
	}
}

func TestJumpServerConnectionFileOpensOnlyValidatedGrants(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	data := map[string]any{
		"format": "jumpserver-svnc", "version": 1, "expires_at": time.Now().Add(time.Hour),
		"name": "测试桌面", "host": "nec.example.com", "port": 15901, "host_key": string(ssh.MarshalAuthorizedKey(key)),
		"id": "7acde774-c2ce-4478-a9bc-ddd953f01e51", "value": "sensitive-ticket",
	}
	store := testLibrary(t)
	filename := filepath.Join(t.TempDir(), "Windows.svnc")
	var launched *jumpServerLaunch
	open := func(l *jumpServerLaunch) error { launched = l; return nil }
	load := func() ImportResult {
		t.Helper()
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filename, raw, 0600); err != nil {
			t.Fatal(err)
		}
		launched = nil
		result, err := store.importConnectionFiles([]string{filename}, open)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(result)
		if len(result.Library.Servers) != 0 || result.Added != 0 || strings.Contains(string(b), "sensitive-ticket") {
			t.Fatal("file grant leaked into the connection library or import result")
		}
		return result
	}
	if result := load(); len(result.Errors) != 0 || launched == nil {
		t.Fatalf("open failed: %v", result.Errors)
	}
	if _, err := readConnectionFile(filename, nil); err == nil {
		t.Fatal("file grant accepted without a launch handler")
	}
	if !launched.server.FromJumpServerFile || !launched.server.FromJumpServer || launched.profile.Port != 15901 ||
		launched.profile.User != "JMS-"+data["id"].(string) || launched.profile.SSHPassword != "sensitive-ticket" ||
		launched.profile.hostKeyCallback("", "")("", nil, key) != nil {
		t.Fatal("invalid NEC file grant")
	}
	b, _ := json.Marshal(launched.server)
	if strings.Contains(string(b), "sensitive-ticket") {
		t.Fatal("ticket leaked to the page")
	}
	for field, bad := range map[string]any{
		"version": 2, "format": "svnc", "host_key": "invalid", "expires_at": time.Now().Add(-time.Minute),
		"port": 0, "id": "not-a-uuid", "value": "", "connections": []string{}, "unknown": true,
	} {
		original, exists := data[field]
		data[field] = bad
		if result := load(); len(result.Errors) != 1 || launched != nil {
			t.Errorf("accepted invalid %s", field)
		}
		if exists {
			data[field] = original
		} else {
			delete(data, field)
		}
	}
}
