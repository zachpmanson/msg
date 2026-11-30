package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJSONPasswordFiles(t *testing.T) {
	dir := configTestDir(t)
	configDir := t.TempDir()
	path := filepath.Join(configDir, "accounts.json")
	t.Setenv("MSG_CONFIG", path)
	writeTestConfig(t, filepath.Join(dir, "default.secret"), "wrong-from-state-dir")
	writeTestConfig(t, filepath.Join(configDir, "default.secret"), "  dummy password  \r\n")
	secret := filepath.Join(t.TempDir(), "bots.secret")
	link := filepath.Join(configDir, "bots.secret")
	writeTestConfig(t, secret, "named-dummy\n\n")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(FileConfig{
		Accounts: map[string]AccountConfig{
			"default":     {JID: "bot@example.com", PasswordFile: "default.secret"},
			"droid":       {JID: "droid@example.com", PasswordFile: link},
			"unavailable": {JID: "unavailable@example.com", PasswordFile: "missing.secret"},
		},
		AccountAliases: map[string]string{"primary": "default", "robot": "droid"},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeTestConfig(t, path, string(raw))
	for _, tc := range []struct{ name, canonical, want string }{
		{"", "", "  dummy password  "},
		{"primary", "", "  dummy password  "},
		{"robot", "droid", "named-dummy\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account = tc.name
			cfg, err := loadConfig()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Password != tc.want {
				t.Fatal("wrong password or incorrect newline handling")
			}
			if err := selectAccount(); err != nil || account != tc.canonical {
				t.Fatalf("account = %q, error = %v", account, err)
			}
		})
	}
}

func TestJSONPasswordFileErrors(t *testing.T) {
	for _, tc := range []struct {
		name, fields, contents, want string
		mode                         os.FileMode
		cause                        error
	}{
		{"conflict", `"password":"dummy-inline","passwordFile":"secret"`, "", "set only one", 0600, nil},
		{"missing", `"passwordFile":"missing"`, "", "reading passwordFile", 0600, fs.ErrNotExist},
		{"directory", `"passwordFile":"."`, "", "must be a regular file", 0600, nil},
		{"empty", `"passwordFile":"secret"`, "", "is empty", 0600, nil},
		{"newline only", `"passwordFile":"secret"`, "\r\n", "is empty", 0600, nil},
		{"unreadable", `"passwordFile":"secret"`, "dummy-from-file", "reading passwordFile", 0000, fs.ErrPermission},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.mode == 0000 && os.Geteuid() == 0 {
				t.Skip("permission test requires an unprivileged user")
			}
			dir := configTestDir(t)
			if err := os.WriteFile(filepath.Join(dir, "secret"), []byte(tc.contents), tc.mode); err != nil {
				t.Fatal(err)
			}
			writeTestConfig(t, filepath.Join(dir, ".env"), "XMPP_JID=legacy@example.com\nXMPP_PASSWORD=legacy-dummy\n")
			writeTestConfig(t, filepath.Join(dir, "config.json"), `{"accounts":{"default":{"jid":"bot@example.com",`+tc.fields+`}}}`)
			if err := selectAccount(); err != nil {
				t.Fatalf("account selection must not read credentials: %v", err)
			}
			_, err := loadConfig()
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), `account "default"`) {
				t.Fatalf("expected account error containing %q, got %v", tc.want, err)
			}
			if tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Fatalf("wrong cause: %v", err)
			}
			if strings.Contains(err.Error(), "dummy-inline") || strings.Contains(err.Error(), "dummy-from-file") {
				t.Fatal("error exposed credential contents")
			}
		})
	}
}
