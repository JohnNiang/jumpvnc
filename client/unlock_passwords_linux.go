package main

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type secretToolStore struct{ path string }

func newUnlockPasswordStore() passwordStore {
	path, err := exec.LookPath("secret-tool")
	if err != nil || !filepath.IsAbs(path) {
		return nil
	}
	return secretToolStore{path}
}

func (s secretToolStore) run(action, ref, secret string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args := []string{action}
	if action == "store" {
		args = append(args, "--label=JumpVNC Windows unlock")
	}
	args = append(args, "application", "com.jumpserver.jumpvnc", "account", ref)
	cmd := exec.CommandContext(ctx, s.path, args...)
	// With non-TTY pipes secret-tool preserves whitespace on input and output.
	cmd.Stdin = strings.NewReader(secret)
	data, err := cmd.Output()
	if err != nil {
		return nil, errors.New("无法访问系统密钥环")
	}
	return data, nil
}

func (s secretToolStore) Get(ref string) (savedPasswords, error) {
	data, err := s.run("lookup", ref, "")
	defer clear(data)
	return savedPasswords{Unlock: string(data)}, err
}

func (s secretToolStore) Set(ref string, passwords savedPasswords) error {
	_, err := s.run("store", ref, passwords.Unlock)
	return err
}

func (s secretToolStore) Delete(ref string) error {
	_, err := s.run("clear", ref, "")
	return err
}
