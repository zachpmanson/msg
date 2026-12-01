package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mellium.im/xmlstream"
	"mellium.im/xmpp"
	"mellium.im/xmpp/jid"
	"mellium.im/xmpp/stream"
)

func fixedBackoff(j float64) *reconnectBackoff {
	b := newReconnectBackoff()
	b.jitter = func() float64 { return j }
	return b
}

func TestBackoffDoublesUpToCapAndNeverStops(t *testing.T) {
	b := fixedBackoff(1)
	want := []time.Duration{1, 2, 4, 8, 16, 32, 60, 60}
	for i, w := range want {
		if got := b.Next(); got != w*time.Second {
			t.Fatalf("attempt %d: got %s, want %s", i, got, w*time.Second)
		}
	}
	// An outage of any length keeps retrying at the cap; no attempt limit.
	for i := 0; i < 1000; i++ {
		if got := b.Next(); got != reconnectMax {
			t.Fatalf("attempt %d: got %s, want %s", len(want)+i, got, reconnectMax)
		}
	}
}

func TestBackoffJitterStaysWithinHalfToFull(t *testing.T) {
	lo, hi := fixedBackoff(0), fixedBackoff(0.999999)
	for i := 0; i < 10; i++ {
		l, h := lo.Next(), hi.Next()
		ceiling := reconnectMax
		if exp := reconnectBase << i; exp < reconnectMax {
			ceiling = exp
		}
		if l != ceiling/2 || h > ceiling || h < ceiling*99/100 {
			t.Fatalf("attempt %d: range [%s, %s], want [%s, %s]", i, l, h, ceiling/2, ceiling)
		}
	}
	real := newReconnectBackoff()
	for i := 0; i < 100; i++ {
		if d := real.Next(); d < reconnectBase/2 || d > reconnectMax {
			t.Fatalf("attempt %d: %s outside [%s, %s]", i, d, reconnectBase/2, reconnectMax)
		}
	}
}

func TestBackoffResetStartsOver(t *testing.T) {
	b := fixedBackoff(1)
	for i := 0; i < 10; i++ {
		b.Next()
	}
	b.Reset()
	if got := b.Next(); got != reconnectBase {
		t.Fatalf("after reset got %s, want %s", got, reconnectBase)
	}
}

// fakeSASLFailure mimics mellium's internal saslerr.Error, which exposes its
// condition only through TokenReader.
type fakeSASLFailure struct{ condition string }

func (f fakeSASLFailure) Error() string { return "Invalid username or password" }

func (f fakeSASLFailure) TokenReader() xml.TokenReader {
	return xmlstream.Wrap(
		xmlstream.Wrap(nil, xml.StartElement{Name: xml.Name{Space: saslNS, Local: f.condition}}),
		xml.StartElement{Name: xml.Name{Space: saslNS, Local: "failure"}},
	)
}

func TestShouldGiveUp(t *testing.T) {
	notAuthorized := fmt.Errorf("connect: %w", fakeSASLFailure{"not-authorized"})
	cases := []struct {
		name          string
		err           error
		everConnected bool
		want          bool
	}{
		{"bad password on first connect", notAuthorized, false, true},
		{"account disabled on first connect", fakeSASLFailure{"account-disabled"}, false, true},
		{"auth rejected after a good session (server restarting)", notAuthorized, true, false},
		{"temporary auth failure", fakeSASLFailure{"temporary-auth-failure"}, false, false},
		{"server shutdown", stream.SystemShutdown, true, false},
		{"server shutdown before first session", fmt.Errorf("connect: %w", stream.SystemShutdown), false, false},
		{"stream not-authorized is not a credential failure", stream.NotAuthorized, false, false},
		{"connection refused", errors.New("connect: dialing x:5222: connection refused"), true, false},
		{"connection refused before first session", errors.New("connect: dialing x:5222: connection refused"), false, false},
		{"EOF", fmt.Errorf("connect: %w", errors.New("EOF")), false, false},
		{"nil", nil, true, false},
	}
	for _, c := range cases {
		if got := shouldGiveUp(c.err, c.everConnected); got != c.want {
			t.Errorf("%s: shouldGiveUp = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestListenStatusReportsConnectionState(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".listen.state")
	now := time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC)
	s := listenStatus{path: path, now: func() time.Time { return now }}
	if got := s.read(); got != "" {
		t.Fatalf("missing state file read %q", got)
	}
	s.reconnecting(3, 4*time.Second, stream.SystemShutdown)
	if got := s.read(); !strings.Contains(got, "reconnecting (attempt 3, next try at 2026-12-02T01:00:04Z)") || !strings.Contains(got, "system-shutdown") {
		t.Fatalf("reconnecting state = %q", got)
	}
	s.connected()
	if got := s.read(); got != "connected since 2026-12-02T01:00:00Z" {
		t.Fatalf("connected state = %q", got)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

// Connecting (and reconnecting) must never message contacts or rooms:
// presence already announces that the listener is up.
func TestListenConnectedSendsNothing(t *testing.T) {
	var wire bytes.Buffer
	session, err := xmpp.NewSession(context.Background(), jid.MustParse("example.com"), jid.MustParse("bot@example.com/msg"), &wire, xmpp.Ready, xmpp.NewNegotiator(func(*xmpp.Session, *xmpp.StreamConfig) xmpp.StreamConfig { return xmpp.StreamConfig{} }))
	if err != nil {
		t.Fatal(err)
	}
	status := listenStatus{path: filepath.Join(t.TempDir(), ".listen.state"), now: time.Now}
	everConnected := false
	var connectedAt time.Time
	onConnected := listenConnected(status, "bot@example.com", &everConnected, &connectedAt)
	for i := 0; i < 3; i++ {
		onConnected(session)
	}
	if wire.Len() != 0 {
		t.Fatalf("connecting sent stanzas: %q", wire.String())
	}
	if !everConnected || connectedAt.IsZero() || !strings.HasPrefix(status.read(), "connected since") {
		t.Fatalf("connection not recorded: ever=%v at=%v state=%q", everConnected, connectedAt, status.read())
	}
}
