package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCLIHelp(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "msg")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build msg: %v\n%s", err, output)
	}

	for _, scenario := range []struct {
		name            string
		legacy          bool
		json            string
		explicitMissing bool
	}{
		{name: "unconfigured"},
		{name: "legacy configured", legacy: true},
		{name: "malformed JSON", json: "{"},
		{name: "explicit missing JSON", explicitMissing: true},
		{name: "unknown selected JSON account", json: `{"accounts":{"default":{"jid":"bot@example.invalid","password":"test","websocketUrl":"wss://LOOPBACK"}}}`},
		{name: "known JSON account", json: `{"accounts":{"default":{"jid":"bot@example.invalid","password":"test","websocketUrl":"wss://LOOPBACK"},"test":{"jid":"test@example.invalid","password":"test","websocketUrl":"wss://LOOPBACK"}}}`},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			dir := t.TempDir()
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			var connections atomic.Int32
			done := make(chan struct{})
			go func() {
				defer close(done)
				for {
					conn, err := listener.Accept()
					if err != nil {
						return
					}
					connections.Add(1)
					conn.Close()
				}
			}()
			defer func() {
				// Drain any pending connection before checking the counter.
				listener.(*net.TCPListener).SetDeadline(time.Now().Add(25 * time.Millisecond))
				<-done
				listener.Close()
				if got := connections.Load(); got != 0 {
					t.Errorf("help attempted %d XMPP connections; want none", got)
				}
			}()

			if scenario.legacy {
				config := fmt.Sprintf("XMPP_JID=bot@example.invalid\nXMPP_PASSWORD=test\nXMPP_TO=recipient@example.invalid\nXMPP_ROOM=room@example.invalid\nXMPP_SERVER=%s\nXMPP_API_URL=http://%s\nXMPP_API_USER=test@example.invalid\nXMPP_API_PASSWORD=test\n", listener.Addr(), listener.Addr())
				for _, name := range []string{".env", ".env.test"} {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(config), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}

			if scenario.json != "" {
				config := strings.ReplaceAll(scenario.json, "LOOPBACK", listener.Addr().String())
				if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(config), 0600); err != nil {
					t.Fatal(err)
				}
			}

			topLevel := []string{"usage:\n", "msg send", "msg room", "--as <account>", "msg --help", "alias: -h"}
			type helpCase struct{ args, want []string }
			var tests []helpCase
			for _, args := range [][]string{
				{"--help"},
				{"-h"},
				{"--as", "test", "--help"},
				{"--as=test", "-h"},
				{"--help", "--as", "test"},
			} {
				tests = append(tests, helpCase{args, topLevel})
			}
			for _, test := range []helpCase{
				{[]string{"room", "--help"}, []string{"room", "--thread", "--reply", "XMPP_ROOM", "room -- --help"}},
				{[]string{"room", "-h"}, []string{"room"}},
				{[]string{"--as", "test", "room", "--help"}, []string{"room"}},
				{[]string{"room", "--as=test", "-h"}, []string{"room"}},
				{[]string{"room", "--help", "--as", "test"}, []string{"room"}},
				{[]string{"room", "--thread", "t", "--reply=s", "--help"}, []string{"room"}},
				{[]string{"room", "hello", "--thread", "--help"}, []string{"room"}},
				{[]string{"room", "hello", "--as", "--help"}, []string{"room"}},
				{[]string{"room", "--help", "--", "hello"}, []string{"room"}},
				{[]string{"send", "hello", "--help"}, []string{"send", "to-jid", "--thread", "--reply"}},
				{[]string{"typing", "--room", "--help"}, []string{"typing", "--room"}},
				{[]string{"send-file", "--help"}, []string{"send-file", "--thread"}},
				{[]string{"room-file", "--help"}, []string{"room-file", "--thread"}},
				{[]string{"react", "--help"}, []string{"react", "--room", "--id"}},
				{[]string{"disco", "--help"}, []string{"disco"}},
				{[]string{"register", "--help"}, []string{"register", "XMPP_API_URL"}},
				{[]string{"check", "--follow", "--help"}, []string{"check", "--follow", "--since", "--in", "--no-receipt"}},
				{[]string{"listen", "-b", "-h"}, []string{"listen", "--background", "--no-last-activity"}},
				{[]string{"status", "--help"}, []string{"status"}},
				{[]string{"stop", "--help"}, []string{"stop"}},
			} {
				want := append([]string{"usage: msg " + test.want[0]}, test.want[1:]...)
				tests = append(tests, helpCase{test.args, want})
			}
			for _, test := range tests {
				args := test.args
				t.Run(strings.Join(args, " "), func(t *testing.T) {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					cmd := exec.CommandContext(ctx, binary, args...)
					cmd.Dir = dir
					// Never discover real account credentials or use a real proxy.
					cmd.Env = []string{"MSG_DIR=" + dir, "HOME=" + dir, "XDG_CONFIG_HOME=" + dir, "NO_PROXY=*"}
					if scenario.explicitMissing {
						cmd.Env = append(cmd.Env, "MSG_CONFIG="+filepath.Join(dir, "missing.json"))
					}
					var stdout, stderr bytes.Buffer
					cmd.Stdout, cmd.Stderr = &stdout, &stderr
					if err := cmd.Run(); err != nil {
						t.Fatalf("help must exit successfully: %v\nstdout: %s\nstderr: %s", err, &stdout, &stderr)
					}
					for _, want := range test.want {
						if !strings.Contains(stdout.String(), want) {
							t.Errorf("help missing %q: %s", want, &stdout)
						}
					}
					if !strings.HasPrefix(stdout.String(), test.want[0]) {
						t.Errorf("help for the wrong command: %s", &stdout)
					}
					if stderr.Len() != 0 {
						t.Errorf("unexpected stderr: %s", &stderr)
					}
				})
			}
		})
	}

	t.Run("literal help dispatches normally", func(t *testing.T) {
		dir := t.TempDir()
		missing := filepath.Join(dir, "expected-missing-config.json")
		for _, args := range [][]string{{"room", "--", "--help"}, {"send", "--", "-h"}} {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			cmd := exec.CommandContext(ctx, binary, args...)
			cmd.Dir = dir
			cmd.Env = []string{"MSG_CONFIG=" + missing, "HOME=" + dir, "NO_PROXY=*"}
			out, err := cmd.CombinedOutput()
			cancel()
			// Unlike help, a literal send reaches account setup. An explicitly
			// missing config stops it before it could connect to anything.
			if err == nil || !strings.Contains(string(out), missing) {
				t.Errorf("msg %v: expected dispatch to fail on missing config, got %v\n%s", args, err, out)
			}
		}
	})
}

func TestCLIMessageArguments(t *testing.T) {
	for _, test := range []struct {
		name                   string
		args, want             []string
		account, thread, reply string
	}{
		{"ordinary options", []string{"send", "hello", "--thread", "t", "recipient@example.invalid", "--as=test", "--reply=r"}, []string{"hello", "recipient@example.invalid"}, "test", "t", "r"},
		{"literal help", []string{"room", "--as", "test", "--thread=t", "--", "--help"}, []string{"--help"}, "test", "t", ""},
		{"literal account flag", []string{"send", "--", "--as", "recipient@example.invalid"}, []string{"--as", "recipient@example.invalid"}, "", "", ""},
		{"literal thread flag", []string{"room", "--", "--thread=body"}, []string{"--thread=body"}, "", "", ""},
		{"literal reply flag", []string{"room", "--", "--reply=body"}, []string{"--reply=body"}, "", "", ""},
		{"literal delimiter", []string{"room", "--", "--"}, []string{"--"}, "", "", ""},
		{"explicit help-like option value", []string{"room", "hello", "--thread=--help"}, []string{"hello"}, "", "--help", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			account, args, err := extractAccountFlag(test.args)
			if err != nil || account != test.account {
				t.Fatalf("account = %q, err = %v, want %q", account, err, test.account)
			}
			if wantsCommandHelp(args) {
				t.Fatal("regular send treated as a help request")
			}
			thread, reply, rest, err := messageFlags(args[1:])
			if err != nil || thread != test.thread || reply != test.reply || !slices.Equal(rest, test.want) {
				t.Fatalf("thread = %q, reply = %q, args = %q, err = %v; want %q, %q, %q", thread, reply, rest, err, test.thread, test.reply, test.want)
			}
		})
	}
}
