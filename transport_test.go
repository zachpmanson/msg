package main

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mellium.im/xmpp"
	"mellium.im/xmpp/jid"
)

const testXMPPStream = `<stream:stream xmlns='jabber:client' xmlns:stream='http://etherx.jabber.org/streams' from='example.com' id='test' version='1.0'><stream:features/>`

func testXMMPeer(t *testing.T) (*faultWriteConn, net.Conn) {
	t.Helper()
	client, peer := net.Pipe()
	t.Cleanup(func() { client.Close(); peer.Close() })
	// Bound the test independently from the client so failure cannot hang it.
	if err := peer.SetDeadline(time.Now().Add(6 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return &faultWriteConn{Conn: client}, peer
}

type faultWriteConn struct {
	net.Conn
	fail atomic.Bool
}

func (c *faultWriteConn) Write(p []byte) (int, error) {
	if c.fail.Load() {
		return 0, os.ErrDeadlineExceeded
	}
	return c.Conn.Write(p)
}

func openTestXMMPStream(ctx context.Context, c net.Conn) (*xmpp.Session, error) {
	return negotiateTransport(ctx, c, func(ctx context.Context, wire net.Conn) (*xmpp.Session, error) {
		return xmpp.NewClientSession(ctx, jid.MustParse("bot@example.com/msg"), wire)
	})
}

func readXMPPStanza(dec *xml.Decoder, name string) (string, error) {
	tok, err := dec.Token()
	if err != nil {
		return "", err
	}
	start, ok := tok.(xml.StartElement)
	if !ok || start.Name.Local != name {
		return "", fmt.Errorf("expected <%s>, got %v", name, tok)
	}
	var stanza struct {
		Inner string `xml:",innerxml"`
	}
	err = dec.DecodeElement(&stanza, &start)
	return stanza.Inner, err
}

func serveTestXMPPStream(peer net.Conn, run func(*xml.Decoder) error) error {
	dec := xml.NewDecoder(peer)
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if start, ok := tok.(xml.StartElement); ok && start.Name.Local == "stream" {
			break
		}
	}
	if _, err := io.WriteString(peer, testXMPPStream); err != nil {
		return err
	}
	return run(dec)
}

type notifyWriteConn struct {
	net.Conn
	writing chan struct{}
}

func (c notifyWriteConn) Write(p []byte) (int, error) {
	close(c.writing)
	return c.Conn.Write(p)
}

func TestXMPPTransportOwnsWriteDeadline(t *testing.T) {
	client, peer := testXMMPeer(t)
	writing := make(chan struct{})
	wire := &xmppTransport{Conn: notifyWriteConn{client, writing}, writeTimeout: 100 * time.Millisecond}
	done := make(chan error, 1)
	go func() {
		_, err := wire.Write([]byte("unread"))
		done <- err
	}()
	<-writing // Write has armed its deadline, and the peer is not reading.
	if err := wire.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("write error = %v, want timeout", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("clearing Mellium's deadline unbounded the write")
	}
	if _, err := peer.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("peer read error = %v, want EOF", err)
	}
}

func TestXMPPTransportSuccessiveSends(t *testing.T) {
	client, peer := testXMMPeer(t)
	peerDone := make(chan error, 1)
	go func() {
		peerDone <- serveTestXMPPStream(peer, func(dec *xml.Decoder) error {
			for _, want := range []string{"first", "second"} {
				got, err := readXMPPStanza(dec, "message")
				if err != nil {
					return err
				}
				if !strings.Contains(got, ">"+want+"</body>") {
					return fmt.Errorf("message %q missing from %s", want, got)
				}
			}
			return nil
		})
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	session, err := openTestXMMPStream(ctx, client)
	if err != nil {
		t.Fatal(err)
	}
	cancel() // Ending the negotiation context must not close the ready stream.
	for _, body := range []string{"first", "second"} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		err := sendOnSession(ctx, session, "peer@example.com", body)
		cancel()
		if err != nil {
			t.Fatalf("send %q: %v", body, err)
		}
	}
	if err := <-peerDone; err != nil {
		t.Fatal(err)
	}
}

func TestListenReconnectsAfterReceiptWriteError(t *testing.T) {
	first, firstPeer := testXMMPeer(t)
	second, secondPeer := testXMMPeer(t)
	const inbound = `<message from='peer@example.com' type='chat' id='%s'><body>%s</body><request xmlns='urn:xmpp:receipts'/></message>`
	firstDone, secondDone := make(chan error, 1), make(chan error, 1)
	go func() {
		firstDone <- serveTestXMPPStream(firstPeer, func(dec *xml.Decoder) error {
			if _, err := readXMPPStanza(dec, "presence"); err != nil {
				return err
			}
			first.fail.Store(true)
			if _, err := fmt.Fprintf(firstPeer, inbound, "msg1", "hello"); err != nil {
				return err
			}
			// The peer stays open; the write error must close the client socket.
			if _, err := firstPeer.Read(make([]byte, 1)); err != io.EOF {
				return fmt.Errorf("expected client to close socket, got %v", err)
			}
			return nil
		})
	}()
	go func() {
		secondDone <- serveTestXMPPStream(secondPeer, func(dec *xml.Decoder) error {
			if _, err := readXMPPStanza(dec, "presence"); err != nil {
				return err
			}
			if _, err := fmt.Fprintf(secondPeer, inbound, "msg2", "resumed"); err != nil {
				return err
			}
			got, err := readXMPPStanza(dec, "message")
			if err == nil && (!strings.Contains(got, "<received") || !strings.Contains(got, `id="msg2"`)) {
				return fmt.Errorf("missing receipt: %s", got)
			}
			return err
		})
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	clients := []net.Conn{first, second}
	attempt := 0
	received := make(chan string, 2)
	loopDone := make(chan error, 1)
	go func() {
		loopDone <- listenLoop(ctx, "bot@example.com/msg", listenStatus{now: time.Now}, func(onConnected func(*xmpp.Session)) error {
			if attempt == len(clients) {
				cancel()
				return fmt.Errorf("unexpected extra attempt")
			}
			client := clients[attempt]
			attempt++
			session, err := openTestXMMPStream(ctx, client)
			if err != nil {
				return err
			}
			return listenSession(ctx, &Config{}, session, func(m incoming) {
				received <- m.Body
			}, onConnected, nil, nil, false)
		})
	}()
	for _, want := range []string{"hello", "resumed"} {
		select {
		case got := <-received:
			if got != want {
				t.Fatalf("received %q, want %q", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("did not receive %q: %v", want, ctx.Err())
		}
	}
	for _, done := range []chan error{firstDone, secondDone} {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	secondPeer.Close()
	if err := <-loopDone; err != nil {
		t.Fatal(err)
	}
	if attempt != 2 {
		t.Fatalf("attempts = %d, want 2", attempt)
	}
}
