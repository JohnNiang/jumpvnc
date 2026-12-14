package main

import "testing"

func TestParseFileLocation(t *testing.T) {
	legacy := parseFileLocation([]byte(`{"root":"/home/user","home":true}`))
	if legacy == nil || legacy.Root != "/home/user" || !legacy.Home || legacy.Permissions != nil {
		t.Fatalf("unexpected legacy location: %+v", legacy)
	}
	for _, data := range []string{
		`{"permissions":{"upload":false,"download":true}}`,
		`{"root":"bad\npath","home":true,"permissions":{"upload":false,"download":true}}`,
	} {
		location := parseFileLocation([]byte(data))
		if location == nil || location.Root != "" || location.Home || location.Permissions == nil ||
			*location.Permissions != (FilePermissions{Download: true}) {
			t.Errorf("expected download-only permissions without a path for %s", data)
		}
	}
	for _, data := range []string{`{}`, `{"root":"bad\npath"}`, `{"permissions":`} {
		if parseFileLocation([]byte(data)) != nil {
			t.Errorf("accepted invalid location: %s", data)
		}
	}
}
