package main

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func fixedClock(now time.Time) func() time.Time {
	return func() time.Time { return now }
}

func readActivityT(t *testing.T, path string) time.Time {
	t.Helper()
	ts, ok := readActivity(path)
	if !ok {
		t.Fatalf("no readable activity record at %s", path)
	}
	return ts
}

// A reader must not reject a record another invocation published around the
// time it sampled the clock: the clock is sampled after the read.
func TestDelayedReaderAcceptsConcurrentlyPublishedActivity(t *testing.T) {
	t.Setenv("MSG_DIR", t.TempDir())
	path, _ := dataFile("last_activity")
	started := activityTestNow.Add(-time.Hour)
	published := activityTestNow
	if err := writeActivity(path, published); err != nil {
		t.Fatal(err)
	}
	// The reader samples the clock at sampled; a concurrent invocation then
	// publishes a slightly later time. Reading after sampling would see that
	// record as future and fall back to startup.
	sampled := published.Add(time.Second)
	concurrent := sampled.Add(time.Millisecond)
	clock := func() time.Time {
		if err := writeActivity(path, concurrent); err != nil {
			t.Fatal(err)
		}
		return sampled
	}
	if got := lastActivity(started, clock); !got.Equal(published) {
		t.Fatalf("reader returned %v, want %v (not the startup fallback)", got, published)
	}
	if got := lastActivity(started, fixedClock(concurrent)); !got.Equal(concurrent) {
		t.Fatalf("next read returned %v, want %v", got, concurrent)
	}
	// Genuinely future records are still rejected.
	if got := lastActivity(started, fixedClock(sampled)); !got.Equal(started) {
		t.Fatalf("future record accepted: %v", got)
	}
}

func TestOutOfOrderWriterCannotRegressActivity(t *testing.T) {
	t.Setenv("MSG_DIR", t.TempDir())
	path, _ := dataFile("last_activity")
	older := activityTestNow
	newer := older.Add(time.Second)
	if err := writeActivity(path, newer); err != nil {
		t.Fatal(err)
	}
	if err := writeActivity(path, older); err != nil {
		t.Fatal(err)
	}
	if got := readActivityT(t, path); !got.Equal(newer) {
		t.Fatalf("older writer regressed activity to %v", got)
	}
	if err := writeActivity(path, newer.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := readActivityT(t, path); !got.Equal(newer.Add(time.Second)) {
		t.Fatalf("newer writer did not advance activity: %v", got)
	}

	// A record from the future (clock skew, corruption) must not pin the
	// clock forever: the next real activity replaces it.
	if err := os.WriteFile(path, []byte(time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeActivity(path, older); err != nil {
		t.Fatal(err)
	}
	if got := readActivityT(t, path); !got.Equal(older) {
		t.Fatalf("future record was not replaced: %v", got)
	}
}

func TestConcurrentWritersKeepActivityMonotonic(t *testing.T) {
	t.Setenv("MSG_DIR", t.TempDir())
	path, _ := dataFile("last_activity")
	const writers = 64
	stamps := make([]time.Time, writers)
	for i := range stamps {
		stamps[i] = activityTestNow.Add(time.Duration(i) * time.Millisecond)
	}
	rand.Shuffle(len(stamps), func(i, j int) { stamps[i], stamps[j] = stamps[j], stamps[i] })

	stop := make(chan struct{})
	readerDone := make(chan error, 1)
	go func() {
		var last time.Time
		for {
			select {
			case <-stop:
				readerDone <- nil
				return
			default:
			}
			if ts, ok := readActivity(path); ok {
				if ts.Before(last) {
					readerDone <- fmt.Errorf("activity moved backwards from %v to %v", last, ts)
					return
				}
				last = ts
			}
		}
	}()

	var wg sync.WaitGroup
	for _, ts := range stamps {
		wg.Add(1)
		go func(ts time.Time) {
			defer wg.Done()
			if err := writeActivity(path, ts); err != nil {
				t.Error(err)
			}
		}(ts)
	}
	wg.Wait()
	close(stop)
	if err := <-readerDone; err != nil {
		t.Fatal(err)
	}
	want := activityTestNow.Add((writers - 1) * time.Millisecond)
	if got := readActivityT(t, path); !got.Equal(want) {
		t.Fatalf("final activity %v, want latest %v", got, want)
	}
}

// TestActivityWriterHelperProcess is run as a child process by
// TestConcurrentProcessesKeepActivityMonotonic.
func TestActivityWriterHelperProcess(t *testing.T) {
	path := os.Getenv("MSG_ACTIVITY_HELPER_PATH")
	if path == "" {
		t.Skip("helper process only")
	}
	var base int
	if _, err := fmt.Sscan(os.Getenv("MSG_ACTIVITY_HELPER_OFFSET"), &base); err != nil {
		t.Fatal(err)
	}
	var offsets []int
	for i := 0; i < 20; i++ {
		offsets = append(offsets, base+i*100)
	}
	rand.Shuffle(len(offsets), func(i, j int) { offsets[i], offsets[j] = offsets[j], offsets[i] })
	for _, off := range offsets {
		if err := writeActivity(path, activityTestNow.Add(time.Duration(off)*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConcurrentProcessesKeepActivityMonotonic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "last_activity")
	const procs = 8
	cmds := make([]*exec.Cmd, procs)
	for i := range cmds {
		cmd := exec.Command(os.Args[0], "-test.run=^TestActivityWriterHelperProcess$", "-test.count=1")
		cmd.Env = append(os.Environ(),
			"MSG_ACTIVITY_HELPER_PATH="+path,
			fmt.Sprintf("MSG_ACTIVITY_HELPER_OFFSET=%d", i))
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds[i] = cmd
	}
	var last time.Time
	running := procs
	exited := make(chan error, procs)
	for _, cmd := range cmds {
		go func(cmd *exec.Cmd) { exited <- cmd.Wait() }(cmd)
	}
	for running > 0 {
		select {
		case err := <-exited:
			if err != nil {
				t.Fatalf("writer process failed: %v", err)
			}
			running--
		default:
		}
		if ts, ok := readActivity(path); ok {
			if ts.Before(last) {
				t.Fatalf("activity moved backwards from %v to %v", last, ts)
			}
			last = ts
		}
	}
	// Largest offset written: process procs-1, step 19.
	want := activityTestNow.Add(time.Duration(procs-1+19*100) * time.Millisecond)
	if got := readActivityT(t, path); !got.Equal(want) {
		t.Fatalf("final activity %v, want latest %v", got, want)
	}
}
