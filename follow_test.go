package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func appendInbox(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestFollowInboxRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.jsonl")
	appendInbox(t, path, "{\"body\":\"old\"}\n{\"body\":\"in progress")
	var follower inboxFollower
	defer follower.close()
	var out bytes.Buffer
	step := func(initial bool, want string) {
		t.Helper()
		if err := follower.step(context.Background(), path, &out, initial); err != nil {
			t.Fatal(err)
		}
		if out.String() != want {
			t.Fatalf("got %q, want %q", out.String(), want)
		}
		out.Reset()
	}
	step(true, "")
	appendInbox(t, path, "\"}\n{\"body\":\"new")
	step(false, "")
	appendInbox(t, path, "\\nline\",\"thread_id\":\"42\"}\n{\"body\":\"next\"}\n")
	step(false, "{\"body\":\"new\\nline\",\"thread_id\":\"42\"}\n{\"body\":\"next\"}\n")
	step(false, "")
}

func TestFollowInboxRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.jsonl")
	var follower inboxFollower
	defer follower.close()
	var out bytes.Buffer
	step := func(initial bool, want string) {
		t.Helper()
		if err := follower.step(context.Background(), path, &out, initial); err != nil {
			t.Fatal(err)
		}
		if out.String() != want {
			t.Fatalf("got %q, want %q", out.String(), want)
		}
		out.Reset()
	}
	step(true, "") // listener has not created it yet
	appendInbox(t, path, "{}\n")
	step(false, "{}\n")
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	appendInbox(t, path+".old", "{\"old\":1}\n{\"partial\":")
	step(false, "{\"old\":1}\n")
	appendInbox(t, path+".old", "true}\n{\"dropped\":")
	appendInbox(t, path, "{\"replacement\":1}\n")
	step(false, "{\"partial\":true}\n{\"replacement\":1}\n")
	if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	step(false, "{}\n")
	if err := os.WriteFile(path, []byte("{\"regrew\":true}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	step(false, "{\"regrew\":true}\n")
}

func TestFollowInboxCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.jsonl")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- followInbox(ctx, path, &bytes.Buffer{}) }()
	select {
	case err := <-done:
		t.Fatalf("follow exited before cancellation: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("follow did not stop on cancellation")
	}
}

func TestFollowRejectsOneShotFlags(t *testing.T) {
	for _, args := range [][]string{{"--follow", "--since", ""}, {"--in", "-1", "--follow"}} {
		if err := cmdCheck(args); err == nil || !strings.Contains(err.Error(), "cannot be combined") {
			t.Errorf("%v: %v", args, err)
		}
	}
}
