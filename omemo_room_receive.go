//go:build picomemo && cgo

package main

import (
	"encoding/xml"
	"errors"
)

// One explicit peer pin for the receive lab. Transport must bind this pin to
// a verified device bundle and construct the roster for each admitted room join.
type legacyRoomPeerPin struct {
	bare     string
	device   uint32
	identity [32]byte
}

// legacyRoomText keeps the untrusted thread metadata separate from plaintext
// authenticated by the pinned Signal session. It does not change the inbox.
type legacyRoomText struct {
	plaintext []byte
	thread    string
	hasThread bool
}

// receiveLegacyRoomText handles only primary, live groupchat stanzas from the
// joined room. The transport must reject forwarded, delayed, and archived
// stanzas before calling it. A rejected stanza must not take a fallback path.
func receiveLegacyRoomText(roster *legacyRoomRoster, from, typ string, children []xml.Token,
	recipientID uint32, device, prior []byte, pin legacyRoomPeerPin) (legacyRoomText, []byte, error) {
	rejected := errors.New("legacy OMEMO: room sender or device is not trusted")
	if roster == nil || typ != "groupchat" || from == roster.own {
		return legacyRoomText{}, nil, rejected
	}
	bare, ok := roster.resolve(from)
	if !ok || bare != pin.bare {
		return legacyRoomText{}, nil, rejected
	}
	env, err := decodeLegacyOMEMOEnvelope(children, recipientID)
	if err != nil {
		return legacyRoomText{}, nil, err
	}
	if env.SID != pin.device {
		return legacyRoomText{}, nil, rejected
	}
	plaintext, next, err := decryptLegacyText(device, prior, pin.identity, env)
	if err != nil {
		return legacyRoomText{}, nil, err
	}
	return legacyRoomText{plaintext: plaintext, thread: env.Thread, hasThread: env.HasThread}, next, nil
}
