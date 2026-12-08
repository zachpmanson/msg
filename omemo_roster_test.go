package main

import (
	"fmt"
	"testing"
)

const (
	rosterRoom = "room@conference.example"
	rosterOwn  = rosterRoom + "/Me"
	rosterPeer = rosterRoom + "/Alice"
	rosterX    = `<x xmlns="http://jabber.org/protocol/muc#user">`
	rosterItem = `<item jid="Alice@Example.org/Phone"/>`
	rosterSelf = `<item jid="me@example.org/Laptop"/><status code="110"/>`
)

func testLegacyRoomRoster(t *testing.T) *legacyRoomRoster {
	t.Helper()
	r, err := newLegacyRoomRoster(rosterRoom, rosterOwn)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func rosterPresence(t *testing.T, r *legacyRoomRoster, from, typ, contents string) {
	t.Helper()
	_, children := messageChildren(t, `<presence xmlns="jabber:client">`+contents+`</presence>`)
	r.observePresence(from, typ, children)
}

func wantRosterBinding(t *testing.T, r *legacyRoomRoster, from, want string) {
	t.Helper()
	got, ok := r.resolve(from)
	if got != want || ok != (want != "") {
		t.Fatalf("resolve(%q) = %q, %v; want %q, %v", from, got, ok, want, want != "")
	}
}

func TestLegacyRoomRosterConfig(t *testing.T) {
	for _, tc := range []struct{ room, own string }{
		{"", ""}, {rosterRoom, rosterRoom}, {rosterRoom, rosterRoom + "/"},
		{rosterRoom, "elsewhere@conference.example/Me"}, {rosterOwn, rosterOwn},
		{"conference.example", "conference.example/Me"},
	} {
		if r, err := newLegacyRoomRoster(tc.room, tc.own); r != nil || err == nil {
			t.Errorf("accepted room %q, own %q", tc.room, tc.own)
		}
	}
}

func TestLegacyRoomRosterJoinGate(t *testing.T) {
	r := testLegacyRoomRoster(t)
	rosterPresence(t, r, rosterPeer, "", rosterX+rosterItem+`<status code="110"/></x>`)
	wantRosterBinding(t, r, rosterPeer, "")
	for _, tc := range []struct{ from, typ, contents string }{
		{rosterRoom + "/me", "", rosterSelf},
		{"Room@conference.example/Me", "", rosterSelf},
		{"other@conference.example/Me", "", rosterSelf},
		{rosterOwn, "probe", rosterSelf},
		{rosterOwn, "available", rosterSelf}, // This is not the wire spelling.
		{rosterOwn, "", rosterItem},
		{rosterOwn, "", rosterItem + `<wrapper><status code="110"/></wrapper>`},
		{rosterOwn, "", rosterItem + `<status xmlns="urn:foreign" code="110"/>`},
		{rosterOwn, "", rosterItem + `<status xmlns:p="urn:foreign" p:code="110"/>`},
		{rosterOwn, "", rosterItem + `<status code="110" code="100"/>`},
		{rosterOwn, "", rosterItem + `<status code="0110"/>`},
		{rosterOwn, "", `<item jid="example.org"/><status code="110"/>`},
	} {
		rosterPresence(t, r, tc.from, tc.typ, rosterX+tc.contents+`</x>`)
		wantRosterBinding(t, r, rosterPeer, "")
	}

	rosterPresence(t, r, rosterPeer, "", rosterX+rosterItem+`</x>`)
	rosterPresence(t, r, rosterOwn, "", `<m:x xmlns:m="http://jabber.org/protocol/muc#user">`+
		`<m:status code="100"/><m:status code="110"/><m:item jid="me@example.org/Laptop"/></m:x>`)
	wantRosterBinding(t, r, rosterPeer, "alice@example.org")
	wantRosterBinding(t, r, rosterOwn, "me@example.org")
	for _, from := range []string{rosterRoom, rosterRoom + "/alice", "other@conference.example/Alice", "alice@example.org"} {
		wantRosterBinding(t, r, from, "")
	}
}

func TestLegacyRoomRosterMalformedReplacement(t *testing.T) {
	for _, tc := range []struct{ name, contents string }{
		{"none", ``},
		{"non-MUC x", `<x xmlns="urn:foreign">` + rosterItem + `</x>`},
		{"nested x", `<wrapper>` + rosterX + rosterItem + `</x></wrapper>`},
		{"x duplicated", rosterX + rosterItem + `</x>` + rosterX + `</x>`},
		{"no item", rosterX + `</x>` + rosterItem},
		{"nested item", rosterX + `<wrapper>` + rosterItem + `</wrapper></x>`},
		{"foreign item", rosterX + `<item xmlns="urn:foreign" jid="fake@example.org"/></x>`},
		{"duplicate item", rosterX + rosterItem + `<item/></x>`},
		{"missing jid", rosterX + `<item nick="Alice"/></x>`},
		{"foreign jid", rosterX + `<item xmlns:f="urn:foreign" f:jid="fake@example.org"/></x>`},
		{"duplicate jid", rosterX + `<item jid="alice@example.org" jid="fake@example.org"/></x>`},
		{"domain only", rosterX + `<item jid="example.org/Phone"/></x>`},
		{"no domain", rosterX + `<item jid="alice@"/></x>`},
		{"invalid domain", rosterX + `<item jid="alice@not a domain"/></x>`},
		{"empty resource", rosterX + `<item jid="alice@example.org/"/></x>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testLegacyRoomRoster(t)
			rosterPresence(t, r, rosterOwn, "", rosterX+rosterSelf+`</x>`)
			rosterPresence(t, r, rosterPeer, "", rosterX+rosterItem+`</x>`)
			wantRosterBinding(t, r, rosterPeer, "alice@example.org")
			rosterPresence(t, r, rosterPeer, "", tc.contents)
			wantRosterBinding(t, r, rosterPeer, "")
			wantRosterBinding(t, r, rosterOwn, "me@example.org")
		})
	}
}

func TestLegacyRoomRosterNicknameChange(t *testing.T) {
	r := testLegacyRoomRoster(t)
	rosterPresence(t, r, rosterOwn, "", rosterX+rosterSelf+`</x>`)
	rosterPresence(t, r, rosterPeer, "", rosterX+rosterItem+`</x>`)

	const changed = rosterRoom + "/New/Nick"
	const item = `<item jid="other@example.org" nick="New/Nick"/>`
	rosterPresence(t, r, "other@conference.example/Alice", "unavailable", rosterX+item+`</x>`)
	rosterPresence(t, r, rosterPeer, "subscribe", rosterX+item+`</x>`)
	wantRosterBinding(t, r, rosterPeer, "alice@example.org")
	rosterPresence(t, r, rosterPeer, "unavailable", rosterX+item+`<status code="303"/></x>`)
	wantRosterBinding(t, r, rosterPeer, "")
	wantRosterBinding(t, r, changed, "")
	rosterPresence(t, r, changed, "", rosterX+item+`</x>`)
	wantRosterBinding(t, r, changed, "other@example.org")
	rosterPresence(t, r, changed, "", rosterX+rosterItem+`</x>`)
	wantRosterBinding(t, r, changed, "alice@example.org")
}

func TestLegacyRoomRosterReset(t *testing.T) {
	for _, tc := range []struct{ from, typ string }{
		{rosterOwn, "unavailable"}, {rosterOwn, "error"}, {rosterRoom, "error"}, {rosterOwn, ""},
	} {
		t.Run(tc.from+" "+tc.typ, func(t *testing.T) {
			r := testLegacyRoomRoster(t)
			rosterPresence(t, r, rosterOwn, "", rosterX+rosterSelf+`</x>`)
			rosterPresence(t, r, rosterPeer, "", rosterX+rosterItem+`</x>`)
			rosterPresence(t, r, "other@conference.example", "error", "")
			wantRosterBinding(t, r, rosterPeer, "alice@example.org")
			reconnected := testLegacyRoomRoster(t)
			rosterPresence(t, reconnected, rosterOwn, "", rosterX+rosterSelf+`</x>`)
			wantRosterBinding(t, reconnected, rosterPeer, "")

			rosterPresence(t, r, tc.from, tc.typ, "")
			wantRosterBinding(t, r, rosterPeer, "")
			const newcomer = rosterRoom + "/Bob"
			rosterPresence(t, r, newcomer, "", rosterX+`<item jid="bob@example.org"/></x>`)
			wantRosterBinding(t, r, newcomer, "")
			rosterPresence(t, r, rosterOwn, "", rosterX+rosterSelf+`</x>`)
			wantRosterBinding(t, r, newcomer, "bob@example.org")
			wantRosterBinding(t, r, rosterPeer, "")
		})
	}
}

func TestLegacyRoomRosterCap(t *testing.T) {
	r := testLegacyRoomRoster(t)
	rosterPresence(t, r, rosterOwn, "", rosterX+rosterSelf+`</x>`)
	for i := 1; i < maxLegacyRoomRoster; i++ {
		rosterPresence(t, r, fmt.Sprintf("%s/guest%d", rosterRoom, i), "", rosterX+rosterItem+`</x>`)
	}
	if len(r.bindings) != maxLegacyRoomRoster {
		t.Fatalf("roster size = %d; want %d", len(r.bindings), maxLegacyRoomRoster)
	}
	rosterPresence(t, r, rosterPeer, "", rosterX+rosterItem+`</x>`)
	wantRosterBinding(t, r, rosterPeer, "")
	first := rosterRoom + "/guest1"
	wantRosterBinding(t, r, first, "alice@example.org")
	rosterPresence(t, r, first, "", rosterX+`<item jid="updated@example.org"/></x>`)
	wantRosterBinding(t, r, first, "updated@example.org")
	rosterPresence(t, r, first, "unavailable", "")
	wantRosterBinding(t, r, rosterPeer, "")
	rosterPresence(t, r, rosterPeer, "", rosterX+rosterItem+`</x>`)
	wantRosterBinding(t, r, rosterPeer, "alice@example.org")
}
