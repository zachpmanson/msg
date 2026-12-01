package main

import (
	"encoding/json"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mellium.im/xmlstream"
	"mellium.im/xmpp/jid"
	"mellium.im/xmpp/stanza"
)

// messageChildren decodes raw as a stanza and returns its start element and
// the tokens inside it, as listen's handler sees them.
func messageChildren(t *testing.T, raw string) (xml.StartElement, []xml.Token) {
	t.Helper()
	d := xml.NewDecoder(strings.NewReader(raw))
	tok, err := d.Token()
	if err != nil {
		t.Fatal(err)
	}
	start := tok.(xml.StartElement)
	toks, err := xmlstream.ReadAll(xmlstream.Inner(d))
	if err != nil {
		t.Fatal(err)
	}
	return start, toks
}

func TestParseMessageMeta(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want messageMeta
	}{
		{
			name: "room message with thread, parent and the room's stanza-id",
			raw: `<message xmlns="jabber:client" from="room@muc.example/alice" type="groupchat" id="abc">
				<body>hi</body>
				<thread parent="1733040000.000001">1733040000.123456</thread>
				<stanza-id xmlns="urn:xmpp:sid:0" by="bot@example" id="spoofed"/>
				<stanza-id xmlns="urn:xmpp:sid:0" by="Room@muc.example" id="room-sid"/>
			</message>`,
			want: messageMeta{Thread: "1733040000.123456", ThreadParent: "1733040000.000001", StanzaID: "room-sid"},
		},
		{
			name: "room message with only someone else's stanza-id",
			raw: `<message xmlns="jabber:client" from="room@muc.example/alice" type="groupchat">
				<body>hi</body>
				<stanza-id xmlns="urn:xmpp:sid:0" by="other@muc.example" id="x"/>
			</message>`,
			want: messageMeta{},
		},
		{
			name: "direct chat ignores the account archive's stanza-id",
			raw: `<message xmlns="jabber:client" from="alice@example/phone" type="chat" id="abc">
				<body>hi</body><thread>t1</thread>
				<stanza-id xmlns="urn:xmpp:sid:0" by="alice@example" id="x"/>
			</message>`,
			want: messageMeta{Thread: "t1"},
		},
		{
			name: "nested thread and stanza-id are not the message's own",
			raw: `<message xmlns="jabber:client" from="room@muc.example/alice" type="groupchat">
				<body>hi</body>
				<x xmlns="urn:example"><thread>inner</thread><stanza-id xmlns="urn:xmpp:sid:0" by="room@muc.example" id="inner"/></x>
			</message>`,
			want: messageMeta{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start, toks := messageChildren(t, tc.raw)
			got := parseMessageMeta(toks, attrVal(start.Attr, "from"), attrVal(start.Attr, "type"))
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestParseForwardedMessageKeepsThread(t *testing.T) {
	raw := `<message xmlns="jabber:client" to="bot@example"><result xmlns="urn:xmpp:mam:2" id="q1"><forwarded xmlns="urn:xmpp:forward:0">
		<delay xmlns="urn:xmpp:delay" stamp="2026-12-01T00:00:00Z"/>
		<message xmlns="jabber:client" from="alice@example/phone" type="chat" id="m1"><body>hi</body><thread>t9</thread></message>
	</forwarded></result></message>`
	d := xml.NewDecoder(strings.NewReader(raw))
	var toks []xml.Token
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		toks = append(toks, xml.CopyToken(tok))
	}
	m := parseForwardedMessage(toks)
	if m == nil || m.Thread != "t9" || m.ID != "m1" || m.Body != "hi" {
		t.Fatalf("got %+v", m)
	}
}

func marshalMessage(t *testing.T, msg outgoingMessage) string {
	t.Helper()
	b, err := xml.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestBuildMessageThread(t *testing.T) {
	room := jid.MustParse("room@muc.example")
	with := marshalMessage(t, buildMessage(room, "id1", "hi", stanza.GroupChatMessage, messageOpts{Thread: "1733040000.123456"}))
	if !strings.Contains(with, "<thread>1733040000.123456</thread>") {
		t.Fatalf("missing thread: %s", with)
	}
	if strings.Contains(with, "request") {
		t.Fatalf("groupchat must not request receipts: %s", with)
	}
	without := marshalMessage(t, buildMessage(room, "id1", "hi", stanza.GroupChatMessage, messageOpts{}))
	if strings.Contains(without, "thread") || strings.Contains(without, "reply") {
		t.Fatalf("plain message changed: %s", without)
	}
}

func TestBuildMessageReply(t *testing.T) {
	room := jid.MustParse("room@muc.example")
	opts := messageOpts{Thread: "t1", Reply: &replyTarget{To: "room@muc.example/zoë", ID: "room-sid", Nick: "zoë", Quote: "> older\nnew ✓ line"}}
	msg := buildMessage(room, "id1", "ok", stanza.GroupChatMessage, opts)
	quote := "> zoë: new ✓ line\n"
	if msg.Body != quote+"ok" {
		t.Fatalf("body = %q", msg.Body)
	}
	if msg.Fallback.Body.End != len([]rune(quote)) || msg.Fallback.Body.Start != 0 {
		t.Fatalf("fallback range %+v must cover the quote in code points", msg.Fallback.Body)
	}
	out := marshalMessage(t, msg)
	for _, want := range []string{
		`<reply xmlns="urn:xmpp:reply:0" to="room@muc.example/zoë" id="room-sid"></reply>`,
		`<fallback xmlns="urn:xmpp:fallback:0" for="urn:xmpp:reply:0"><body start="0" end="18"></body></fallback>`,
		`<thread>t1</thread>`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %s in %s", want, out)
		}
	}
}

func TestReplyQuote(t *testing.T) {
	long := strings.Repeat("a", 70)
	if got, want := replyQuote("bob", long), "> bob: "+strings.Repeat("a", 60)+"…\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := replyQuote("", "\n> only a quote\n"); got != "> > only a quote\n" {
		t.Fatalf("got %q", got)
	}
}

func writeInbox(t *testing.T, entries ...incoming) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "inbox.jsonl")
	var b strings.Builder
	for _, e := range entries {
		line, _ := json.Marshal(e)
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRoomReferencesUseStanzaID(t *testing.T) {
	inbox := writeInbox(t,
		incoming{From: "room@muc.example/alice", Type: "groupchat", ID: "a1", StanzaID: "s1", Body: "first", Thread: "t1"},
		incoming{From: "room@muc.example/bob", Type: "groupchat", StanzaID: "s2", Body: "bridged, no id"},
		incoming{From: "room@muc.example/carol", Type: "groupchat", ID: "r1", StanzaID: "s3", ReactionToID: "s2", Reactions: []string{"👍"}},
		incoming{From: "alice@example/phone", Type: "chat", ID: "d1", Body: "direct"},
	)

	last, ok, err := lastMessageFrom(inbox, "room@muc.example", true)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ref := messageRef(last, true); ref != "s2" {
		t.Fatalf("react target = %q, want the latest non-reaction's stanza-id s2", ref)
	}
	direct, ok, _ := lastMessageFrom(inbox, "alice@example", false)
	if !ok || messageRef(direct, false) != "d1" {
		t.Fatalf("direct react target = %+v", direct)
	}

	for _, id := range []string{"a1", "s1"} {
		m, ok, err := findInboxMessage(inbox, "room@muc.example", id)
		if err != nil || !ok {
			t.Fatal(id, ok, err)
		}
		r := replyTo(m, true)
		if *r != (replyTarget{To: "room@muc.example/alice", ID: "s1", Nick: "alice", Quote: "first"}) {
			t.Fatalf("reply to %s = %+v", id, r)
		}
	}
	m, _, _ := findInboxMessage(inbox, "alice@example", "d1")
	if r := replyTo(m, false); r.To != "alice@example" || r.ID != "d1" {
		t.Fatalf("direct reply = %+v", r)
	}
	if _, ok, _ := findInboxMessage(inbox, "alice@example", "s1"); ok {
		t.Fatal("a room message must not match a direct-chat target")
	}
}

func TestInboxJSONOmitsNewFieldsWhenEmpty(t *testing.T) {
	b, _ := json.Marshal(incoming{Time: "t", From: "f", Body: "b"})
	if string(b) != `{"time":"t","from":"f","body":"b"}` {
		t.Fatalf("got %s", b)
	}
	var old incoming
	if err := json.Unmarshal([]byte(`{"time":"t","from":"f","body":"b","id":"x"}`), &old); err != nil || old.ID != "x" {
		t.Fatal(old, err)
	}
}

func TestMessageTags(t *testing.T) {
	if got := messageTags(incoming{}); got != "" {
		t.Fatalf("got %q", got)
	}
	got := messageTags(incoming{Thread: "1.2", ThreadParent: "0.9", StanzaID: "s1"})
	if got != " [thread 1.2 parent 0.9] [sid s1]" {
		t.Fatalf("got %q", got)
	}
}

func TestDedupKey(t *testing.T) {
	if dedupKey(incoming{ID: "a", StanzaID: "s"}) != "a" || dedupKey(incoming{StanzaID: "s"}) != "sid:s" || dedupKey(incoming{}) != "" {
		t.Fatal("dedup key must prefer the sender id, then the room's stanza-id")
	}
}

func TestTakeFlag(t *testing.T) {
	v, rest, err := takeFlag([]string{"hi", "--thread", "1.2", "to@x"}, "--thread")
	if err != nil || v != "1.2" || strings.Join(rest, ",") != "hi,to@x" {
		t.Fatal(v, rest, err)
	}
	if v, _, _ := takeFlag([]string{"--thread=3.4", "hi"}, "--thread"); v != "3.4" {
		t.Fatal(v)
	}
	if _, _, err := takeFlag([]string{"hi", "--thread"}, "--thread"); err == nil {
		t.Fatal("missing value must fail")
	}
}
