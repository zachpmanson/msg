//go:build picomemo && cgo

package main

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestPicomemoReceiveAuthenticatesBeforeReturningState(t *testing.T) {
	dir := os.Getenv("MSG_OMEMO_TEST_FIXTURE_DIR")
	if dir == "" {
		t.Skip("set MSG_OMEMO_TEST_FIXTURE_DIR to the synthetic Signal Java probe output")
	}
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	store := read("device-state.bin")
	identity := read("payload-sender-id.bin")
	if len(identity) != 33 || identity[0] != 5 {
		t.Fatal("invalid fixture identity")
	}
	var peer [32]byte
	copy(peer[:], identity[1:])
	iv := read("payload-iv.bin")
	if len(iv) != legacyOMEMOIVLen {
		t.Fatal("invalid fixture IV")
	}
	encode := base64.StdEncoding.EncodeToString
	xml := omemoTestEncrypted(`<header sid="8"><key rid="7" prekey="true">`+
		encode(read("payload-wrapped.bin"))+`</key><iv>`+encode(iv)+`</iv></header><payload>`+
		encode(read("payload-cipher.bin"))+`</payload>`) + `<thread> Thread&amp;42 </thread>`
	env, err := decodeLegacyOMEMOEnvelope(omemoTestChildren(t, xml), 7)
	if err != nil || !env.HasThread || env.Thread != " Thread&42 " {
		t.Fatalf("synthetic receive did not preserve thread: %v", err)
	}
	storeBefore := bytes.Clone(store)
	bad := env
	bad.Payload = bytes.Clone(env.Payload)
	bad.Payload[0] ^= 1
	if plain, next, err := decryptLegacyText(store, nil, peer, bad); err == nil || plain != nil || next != nil {
		t.Fatal("tampered payload returned plaintext or successor state")
	}
	otherPeer := peer
	otherPeer[0] ^= 1
	if plain, next, err := decryptLegacyText(store, nil, otherPeer, env); err == nil || plain != nil || next != nil {
		t.Fatal("untrusted identity returned plaintext or successor state")
	}
	if !bytes.Equal(store, storeBefore) {
		t.Fatal("failed receive changed the source snapshot")
	}
	plain, next, err := decryptLegacyText(store, nil, peer, env)
	if err != nil || string(plain) != "Synthetic OMEMO thread payload" || len(next) == 0 {
		t.Fatalf("synthetic receive failed: %v", err)
	}
	if plain, state, err := decryptLegacyText(store, next, peer, env); err == nil || plain != nil || state != nil {
		t.Fatal("replaying an accepted envelope returned plaintext or successor state")
	}

	roster := testLegacyRoomRoster(t)
	rosterPresence(t, roster, rosterPeer, "", rosterX+rosterItem+`</x>`)
	pin := legacyRoomPeerPin{bare: "alice@example.org", device: 8, identity: peer}
	children := omemoTestChildren(t, xml)
	if text, state, err := receiveLegacyRoomText(roster, rosterPeer, "groupchat", children, 7, store, nil, pin); err == nil || text.plaintext != nil || state != nil {
		t.Fatal("receive before verified room join")
	}
	rosterPresence(t, roster, rosterOwn, "", rosterX+rosterSelf+`</x>`)
	wrongDevice := pin
	wrongDevice.device++
	if text, state, err := receiveLegacyRoomText(roster, rosterPeer, "groupchat", children, 7, store, nil, wrongDevice); err == nil || text.plaintext != nil || state != nil {
		t.Fatal("receive from an untrusted device")
	}
	text, state, err := receiveLegacyRoomText(roster, rosterPeer, "groupchat", children, 7, store, nil, pin)
	if err != nil || string(text.plaintext) != string(plain) || !text.hasThread || text.thread != " Thread&42 " || len(state) == 0 {
		t.Fatalf("bound room receive failed: %v", err)
	}
	rosterPresence(t, roster, rosterPeer, "unavailable", "")
	if text, state, err := receiveLegacyRoomText(roster, rosterPeer, "groupchat", children, 7, store, nil, pin); err == nil || text.plaintext != nil || state != nil {
		t.Fatal("receive from an occupant who left")
	}
}
