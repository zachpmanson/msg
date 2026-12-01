package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"strings"
	"time"
)

const (
	reconnectBase = time.Second
	reconnectMax  = 60 * time.Second
	// stableSession is how long a session must stay up before its loss
	// counts as a fresh outage; shorter sessions (a server that accepts and
	// then shuts down again mid-restart) keep growing the delay.
	stableSession = 30 * time.Second
	// connectTimeout bounds dialing and stream negotiation, so a server that
	// accepts TCP but never finishes starting can't wedge the daemon.
	connectTimeout = 30 * time.Second
)

const saslNS = "urn:ietf:params:xml:ns:xmpp-sasl"

// reconnectBackoff is capped exponential backoff with jitter. The zero value
// is not usable; use newReconnectBackoff.
type reconnectBackoff struct {
	base, max time.Duration
	attempt   int
	jitter    func() float64
}

func newReconnectBackoff() *reconnectBackoff {
	return &reconnectBackoff{base: reconnectBase, max: reconnectMax, jitter: rand.Float64}
}

// Next returns the delay before the next attempt: base·2^attempt capped at
// max, then scaled into [½, 1] of that so many daemons don't retry in step.
func (b *reconnectBackoff) Next() time.Duration {
	d := b.max
	if b.attempt < 32 {
		if exp := b.base << b.attempt; exp > 0 && exp < b.max {
			d = exp
		}
	}
	b.attempt++
	return d/2 + time.Duration(b.jitter()*float64(d/2))
}

func (b *reconnectBackoff) Reset() { b.attempt = 0 }

// saslFailureCondition returns the RFC 6120 SASL failure condition (e.g.
// "not-authorized") carried by err, or "" if err is not a SASL failure.
func saslFailureCondition(err error) string {
	var tr interface {
		error
		TokenReader() xml.TokenReader
	}
	if !errors.As(err, &tr) {
		return ""
	}
	r := tr.TokenReader()
	depth := 0
	for {
		tok, err := r.Token()
		if err != nil {
			return ""
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		depth++
		if depth == 1 && (start.Name.Space != saslNS || start.Name.Local != "failure") {
			return ""
		}
		if depth == 2 {
			return start.Name.Local
		}
	}
}

// isCredentialFailure reports whether err means the server rejected this
// account's credentials, which retrying will not fix.
func isCredentialFailure(err error) bool {
	switch saslFailureCondition(err) {
	case "not-authorized", "account-disabled", "credentials-expired", "invalid-authzid":
		return true
	}
	return false
}

// shouldGiveUp reports whether the listen daemon should exit instead of
// reconnecting. Credentials are only trusted to be wrong if they have never
// worked in this process: once a session has succeeded, an auth rejection is
// more likely a server mid-restart than a changed password, so keep retrying.
func shouldGiveUp(err error, everConnected bool) bool {
	return !everConnected && isCredentialFailure(err)
}

// listenStatus is persisted next to the pidfile so `msg status` can say
// whether a running daemon is actually connected.
type listenStatus struct {
	path string
	now  func() time.Time
}

func (s listenStatus) connected() {
	s.write(fmt.Sprintf("connected since %s", s.now().Format(time.RFC3339)))
}

func (s listenStatus) reconnecting(attempt int, wait time.Duration, cause error) {
	s.write(fmt.Sprintf("reconnecting (attempt %d, next try at %s) after: %v",
		attempt, s.now().Add(wait).Format(time.RFC3339), cause))
}

func (s listenStatus) write(line string) {
	if s.path == "" {
		return
	}
	if err := os.WriteFile(s.path, []byte(line+"\n"), 0644); err != nil {
		logf(os.Stderr, "warning: could not write listen state: %v", err)
	}
}

func (s listenStatus) read() string {
	b, err := os.ReadFile(s.path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// logf writes a timestamped daemon log line, so listen.log shows when an
// outage started and how long reconnecting took.
func logf(w io.Writer, format string, args ...any) {
	fmt.Fprintf(w, "%s "+format+"\n", append([]any{time.Now().Format(time.RFC3339)}, args...)...)
}
