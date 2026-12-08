package main

import (
	"encoding/xml"
	"errors"
	"strings"

	"mellium.im/xmpp/jid"
)

const (
	legacyRosterMUCNS   = "http://jabber.org/protocol/muc#user"
	maxLegacyRoomRoster = 256
)

// legacyRoomRoster tracks one room on one connection, in stanza order.
type legacyRoomRoster struct {
	room, own string
	joined    bool
	bindings  map[string]string
}

// newLegacyRoomRoster requires the caller to confirm an authoritative server
// connection and verify via disco that the room is non-anonymous and
// members-only. Use a fresh roster per connection. Room and occupant matching
// uses exact stanza address strings, not just nicknames or normalized aliases.
func newLegacyRoomRoster(room, own string) (*legacyRoomRoster, error) {
	bare, _, _ := strings.Cut(own, "/")
	j, err := jid.Parse(own)
	if bare != room || err != nil || j.Localpart() == "" || j.Resourcepart() == "" {
		return nil, errors.New("legacy room roster requires a bare room JID and its full own occupant JID")
	}
	return &legacyRoomRoster{room: room, own: own, bindings: make(map[string]string)}, nil
}

// observePresence takes the server-delivered presence's from, type, and decoded
// interior tokens. Never feed it message children or forwarded stanzas.
func (r *legacyRoomRoster) observePresence(from, typ string, children []xml.Token) {
	bare, _, full := strings.Cut(from, "/")
	if bare != r.room || (!full && typ != "error") {
		return
	}
	if full {
		if j, err := jid.Parse(from); err != nil || j.Resourcepart() == "" {
			return
		}
	}
	switch typ {
	case "error":
		r.reset()
	case "unavailable":
		if from == r.own {
			r.reset()
		} else {
			delete(r.bindings, from) // A nickname change never transfers a binding.
		}
	case "": // On the wire, available presence has no type.
		delete(r.bindings, from) // A malformed replacement must not leave a stale binding.
		realBare, self := legacyRosterIdentity(children)
		if realBare == "" {
			if from == r.own {
				r.reset() // Losing our own verified presence also closes the room gate.
			}
			return
		}
		if self && from == r.own {
			r.joined = true
		}
		// Do not evict known occupants for a new one. An overflowed occupant
		// needs a new available presence when there is space.
		if len(r.bindings) < maxLegacyRoomRoster {
			r.bindings[from] = realBare
		}
	}
}

func (r *legacyRoomRoster) reset() {
	clear(r.bindings)
	r.joined = false
}

// resolve uses only an exact occupant address, never a message-supplied real JID.
func (r *legacyRoomRoster) resolve(occupant string) (string, bool) {
	if !r.joined {
		return "", false
	}
	bare, ok := r.bindings[occupant]
	return bare, ok
}

func legacyRosterIdentity(children []xml.Token) (bare string, self bool) {
	depth := 0
	var seenX, inX, seenItem bool
	var real string
	for _, token := range children {
		switch t := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				inX = t.Name == (xml.Name{Space: legacyRosterMUCNS, Local: "x"})
				if inX {
					if seenX {
						return "", false
					}
					seenX = true
				}
			} else if depth == 1 && inX && t.Name.Space == legacyRosterMUCNS {
				switch t.Name.Local {
				case "item":
					if seenItem {
						return "", false
					}
					seenItem = true
					real = legacyRosterAttr(t.Attr, "jid")
				case "status":
					self = self || legacyRosterAttr(t.Attr, "code") == "110"
				}
			}
			depth++
		case xml.EndElement:
			if depth == 0 {
				return "", false
			}
			depth--
		}
	}
	if depth != 0 || real == "" {
		return "", false
	}
	j, err := jid.Parse(real)
	if err != nil || j.Localpart() == "" {
		return "", false
	}
	return j.Bare().String(), self
}

// Attributes on XMPP elements are unqualified. Treat duplicates as missing.
func legacyRosterAttr(attrs []xml.Attr, name string) string {
	var value *xml.Attr
	for i := range attrs {
		if attrs[i].Name == (xml.Name{Local: name}) {
			if value != nil {
				return ""
			}
			value = &attrs[i]
		}
	}
	if value == nil {
		return ""
	}
	return value.Value
}
