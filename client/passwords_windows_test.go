package main

import (
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsCredentialTargets(t *testing.T) {
	ref := "unlock-" + rand.Text()
	for _, tc := range []struct {
		store windowsPasswordStore
		want  string
	}{
		{windowsPasswordStore{unlock: true}, "JumpVNC/" + ref},
		{windowsPasswordStore{}, "JumpVNC/connection/" + ref},
	} {
		target, err := tc.store.target(ref)
		if err != nil || windows.UTF16PtrToString(target) != tc.want {
			t.Fatalf("unexpected credential target for unlock=%t: %v", tc.store.unlock, err)
		}
		if _, err := tc.store.target(ref + "\x00suffix"); err == nil {
			t.Fatal("accepted a credential reference containing NUL")
		}
	}
}

func TestWindowsConnectionCredentials(t *testing.T) {
	if os.Getenv("SVNC_TEST_KEYCHAIN") != "1" {
		t.Skip("requires a user session with Windows Credential Manager")
	}
	// Use the same synthetic reference in both stores to exercise isolation.
	ref := "unlock-" + rand.Text()
	connection, unlock := newPasswordStore(), newUnlockPasswordStore()
	for _, store := range []passwordStore{connection, unlock} {
		t.Cleanup(func() {
			if err := store.Delete(ref); err != nil {
				t.Error(err)
			}
		})
	}
	original := savedPasswords{Unlock: "unlock fixture"}
	if err := unlock.Set(ref, original); err != nil {
		t.Fatal(err)
	}
	updated := savedPasswords{VNC: "updated fixture"}
	for _, want := range []savedPasswords{
		{SSH: "SVNC fixture"},
		{VNC: "桌面 \"fixture\"\n", SSH: " tunnel fixture "},
		updated,
	} {
		if err := connection.Set(ref, want); err != nil {
			t.Fatal(err)
		}
		if got, err := connection.Get(ref); err != nil || got != want {
			t.Fatalf("connection credential did not round-trip: %v", err)
		}
	}
	oversized := savedPasswords{SSH: strings.Repeat("界", maxCredentialBlob/3+1)}
	if err := connection.Set(ref, oversized); err == nil || !strings.Contains(err.Error(), "超出") {
		t.Fatalf("expected a credential size validation error, got %v", err)
	}
	if err := connection.Set(ref, original); err == nil {
		t.Fatal("accepted an unlock password as a connection credential")
	}
	if got, err := connection.Get(ref); err != nil || got != updated {
		t.Fatalf("rejected update changed the connection credential: %v", err)
	}
	if err := connection.Delete(ref); err != nil {
		t.Fatal(err)
	}
	if _, err := connection.Get(ref); !errors.Is(err, errPasswordNotFound) {
		t.Fatalf("deleted credential returned unexpected error: %v", err)
	}
	if got, err := unlock.Get(ref); err != nil || got != original {
		t.Fatalf("connection operations affected the unlock credential: %v", err)
	}
}
