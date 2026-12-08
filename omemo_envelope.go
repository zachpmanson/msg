package main

import (
	"encoding/base64"
	"encoding/xml"
	"strconv"
	"strings"
)

const (
	legacyOMEMONS = "eu.siacs.conversations.axolotl"
	// Conversations uses Java int device IDs with extended registration IDs.
	maxOMEMODeviceID = 1<<31 - 1
	legacyOMEMOIVLen = 12

	// Local decoder limits, not protocol maxima. These bound work and memory
	// inside the envelope, after the stanza's XML tokens have been obtained.
	maxOMEMOKeys    = 256
	maxOMEMOKey     = 4 << 10
	maxOMEMOPayload = 64 << 10
	maxOMEMOThread  = 4 << 10
	maxOMEMOAttrs   = 16
)

// legacyOMEMOEnvelope holds opaque wire data for one recipient. Parsing does
// not authenticate any of it, including the sender ID and the outer thread.
type legacyOMEMOEnvelope struct {
	SID, RID  uint32
	PreKey    bool
	Key       []byte
	IV        [legacyOMEMOIVLen]byte
	Payload   []byte
	Thread    string
	HasThread bool
}

type omemoEnvelopeErrorKind string

const (
	omemoMissing        omemoEnvelopeErrorKind = "missing"
	omemoDuplicate      omemoEnvelopeErrorKind = "duplicate"
	omemoWrongNamespace omemoEnvelopeErrorKind = "wrong namespace"
	omemoMalformed      omemoEnvelopeErrorKind = "malformed"
	omemoTooLarge       omemoEnvelopeErrorKind = "limit exceeded"
	omemoWrongRecipient omemoEnvelopeErrorKind = "wrong recipient"
)

type omemoEnvelopeError struct {
	Kind   omemoEnvelopeErrorKind
	Field  string
	Detail string
}

func (e *omemoEnvelopeError) Error() string {
	s := "legacy OMEMO " + e.Field + ": " + string(e.Kind)
	if e.Detail != "" {
		s += " (" + e.Detail + ")"
	}
	return s
}

func omemoError(kind omemoEnvelopeErrorKind, field, detail string) error {
	return &omemoEnvelopeError{Kind: kind, Field: field, Detail: detail}
}

// decodeLegacyOMEMOEnvelope consumes the decoded tokens inside a <message>,
// not its start/end tags. Only direct children can supply encrypted data or
// thread metadata. This is a text envelope decoder, not a key transport decoder
// or a plaintext fallback; it never reads <body> as message content.
func decodeLegacyOMEMOEnvelope(children []xml.Token, recipientID uint32) (legacyOMEMOEnvelope, error) {
	var env legacyOMEMOEnvelope
	if recipientID == 0 || recipientID > maxOMEMODeviceID {
		return env, omemoError(omemoMalformed, "recipient ID", "expected positive int31")
	}
	p := omemoTokens(children)
	var encrypted bool
	err := p.children(xml.Name{}, func(elem xml.StartElement) error {
		switch elem.Name.Local {
		case "encrypted":
			if elem.Name.Space != legacyOMEMONS {
				return omemoError(omemoWrongNamespace, "encrypted", "expected legacy OMEMO")
			}
			if encrypted {
				return omemoError(omemoDuplicate, "encrypted", "")
			}
			encrypted = true
			return p.encrypted(elem, &env, recipientID)
		case "thread":
			if !isClientNS(elem.Name.Space) {
				return omemoError(omemoWrongNamespace, "thread", "expected stanza namespace")
			}
			if env.HasThread {
				return omemoError(omemoDuplicate, "thread", "")
			}
			if err := omemoAttrs(elem, "parent"); err != nil {
				return err
			}
			text, n, err := p.leaf(elem.Name, maxOMEMOThread)
			if err != nil {
				return err
			}
			var b strings.Builder
			b.Grow(n)
			for _, tok := range text {
				b.Write(tok.(xml.CharData))
			}
			env.Thread, env.HasThread = b.String(), true
			return nil
		default:
			return p.skipSibling(elem.Name)
		}
	})
	if err != nil {
		return legacyOMEMOEnvelope{}, err
	}
	if !encrypted {
		return legacyOMEMOEnvelope{}, omemoError(omemoMissing, "encrypted", "")
	}
	if env.RID == 0 {
		return legacyOMEMOEnvelope{}, omemoError(omemoWrongRecipient, "key/@rid", "no key for the selected recipient")
	}
	return env, nil
}

func (p *omemoTokens) encrypted(elem xml.StartElement, env *legacyOMEMOEnvelope, recipientID uint32) error {
	if err := omemoAttrs(elem); err != nil {
		return err
	}
	err := p.children(elem.Name, func(child xml.StartElement) error {
		switch child.Name.Local {
		case "header":
			if env.SID != 0 {
				return omemoError(omemoDuplicate, "header", "")
			}
			return p.header(child, env, recipientID)
		case "payload":
			if env.Payload != nil {
				return omemoError(omemoDuplicate, "payload", "")
			}
			if err := omemoAttrs(child); err != nil {
				return err
			}
			var err error
			env.Payload, err = p.binary(child.Name, maxOMEMOPayload, true)
			return err
		default:
			return omemoError(omemoMalformed, "encrypted", "expected header or payload child")
		}
	})
	if err != nil {
		return err
	}
	if env.SID == 0 {
		return omemoError(omemoMissing, "header", "")
	}
	if env.Payload == nil {
		return omemoError(omemoMissing, "payload", "text envelope requires a payload")
	}
	return nil
}

func (p *omemoTokens) header(elem xml.StartElement, env *legacyOMEMOEnvelope, recipientID uint32) error {
	if err := omemoAttrs(elem, "sid"); err != nil {
		return err
	}
	sid, err := omemoID(elem, "sid", "header/@sid")
	if err != nil {
		return err
	}
	env.SID = sid
	var keys int
	var ivSeen bool
	err = p.children(elem.Name, func(child xml.StartElement) error {
		switch child.Name.Local {
		case "key":
			keys++
			if keys > maxOMEMOKeys {
				return omemoError(omemoTooLarge, "key", "too many recipient keys")
			}
			return p.key(child, env, recipientID)
		case "iv":
			if ivSeen {
				return omemoError(omemoDuplicate, "iv", "")
			}
			if err := omemoAttrs(child); err != nil {
				return err
			}
			iv, err := p.binary(child.Name, legacyOMEMOIVLen, true)
			if err != nil {
				return err
			}
			if len(iv) != legacyOMEMOIVLen {
				return omemoError(omemoMalformed, "iv", "expected 12 decoded bytes")
			}
			copy(env.IV[:], iv)
			ivSeen = true
			return nil
		default:
			return omemoError(omemoMalformed, "header", "expected key or iv child")
		}
	})
	if err != nil {
		return err
	}
	if !ivSeen {
		return omemoError(omemoMissing, "iv", "")
	}
	return nil
}

func (p *omemoTokens) key(elem xml.StartElement, env *legacyOMEMOEnvelope, recipientID uint32) error {
	if err := omemoAttrs(elem, "rid", "prekey"); err != nil {
		return err
	}
	rid, err := omemoID(elem, "rid", "key/@rid")
	if err != nil {
		return err
	}
	var prekey bool
	for _, attr := range elem.Attr {
		if attr.Name == (xml.Name{Local: "prekey"}) {
			switch attr.Value {
			case "true", "1":
				prekey = true
			case "false", "0":
			default:
				return omemoError(omemoMalformed, "key/@prekey", "expected XML boolean")
			}
		}
	}
	selected := rid == recipientID
	// Room headers can contain several JIDs' devices. Only the selected RID
	// must be unambiguous; we do not try keys or resolve collisions by JID.
	if selected && env.RID != 0 {
		return omemoError(omemoDuplicate, "key/@rid", "multiple keys for the selected recipient")
	}
	key, err := p.binary(elem.Name, maxOMEMOKey, selected)
	if err != nil {
		return err
	}
	if selected {
		env.RID, env.PreKey, env.Key = rid, prekey, key
	}
	return nil
}

// omemoTokens is a cursor over already-decoded tokens; it neither reparses
// XML nor copies the stanza. A zero parent name denotes the message interior.
type omemoTokens []xml.Token

func (p *omemoTokens) next() xml.Token {
	tok := (*p)[0]
	*p = (*p)[1:]
	return tok
}

func (p *omemoTokens) children(parent xml.Name, visit func(xml.StartElement) error) error {
	field := parent.Local
	if field == "" {
		field = "message"
	}
	for len(*p) > 0 {
		switch tok := p.next().(type) {
		case xml.StartElement:
			if parent.Space == legacyOMEMONS && tok.Name.Space != legacyOMEMONS {
				return omemoError(omemoWrongNamespace, field, "expected legacy OMEMO child namespace")
			}
			if err := visit(tok); err != nil {
				return err
			}
		case xml.EndElement:
			if parent.Local != "" && tok.Name == parent {
				return nil
			}
			return omemoError(omemoMalformed, field, "unexpected closing tag")
		case xml.CharData:
			for _, c := range tok {
				if !omemoXMLSpace(c) {
					return omemoError(omemoMalformed, field, "unexpected text")
				}
			}
		default:
			return omemoError(omemoMalformed, field, "expected elements and whitespace only")
		}
	}
	if parent.Local != "" {
		return omemoError(omemoMalformed, field, "missing closing tag")
	}
	return nil
}

// Ignore unrelated stanza extensions as units, never searching their content
// for a candidate. The XML decoder has already checked their inner nesting.
func (p *omemoTokens) skipSibling(name xml.Name) error {
	depth := 1
	for len(*p) > 0 {
		switch tok := p.next().(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
			if depth == 0 {
				if tok.Name != name {
					return omemoError(omemoMalformed, "message", "unexpected closing tag")
				}
				return nil
			}
		}
	}
	return omemoError(omemoMalformed, "message", "missing closing tag")
}

// leaf validates text-only content and bounds the aggregate size across all
// CharData tokens before any text concatenation or binary allocation.
func (p *omemoTokens) leaf(name xml.Name, limit int) ([]xml.Token, int, error) {
	text := *p
	n := 0
	for i := 0; len(*p) > 0; i++ {
		switch tok := p.next().(type) {
		case xml.CharData:
			if len(tok) > limit-n {
				return nil, 0, omemoError(omemoTooLarge, name.Local, "text byte limit")
			}
			n += len(tok)
		case xml.EndElement:
			if tok.Name != name {
				return nil, 0, omemoError(omemoMalformed, name.Local, "unexpected closing tag")
			}
			return text[:i], n, nil
		default:
			return nil, 0, omemoError(omemoMalformed, name.Local, "expected text only")
		}
	}
	return nil, 0, omemoError(omemoMalformed, name.Local, "missing closing tag")
}

func (p *omemoTokens) binary(name xml.Name, limit int, keep bool) ([]byte, error) {
	b64 := base64.StdEncoding.Strict()
	// Permit wrapped/indented base64, but also cap bytes spent on whitespace.
	text, n, err := p.leaf(name, b64.EncodedLen(limit)*2)
	if err != nil {
		return nil, err
	}
	var out []byte
	if keep {
		out = make([]byte, 0, min(limit, b64.DecodedLen(n)))
	}
	var quartet [4]byte
	var decoded [3]byte
	nq, total := 0, 0
	padded := false
	for _, tok := range text {
		for _, c := range tok.(xml.CharData) {
			if omemoXMLSpace(c) {
				continue
			}
			if padded {
				return nil, omemoError(omemoMalformed, name.Local, "data after base64 padding")
			}
			quartet[nq] = c
			nq++
			if nq != len(quartet) {
				continue
			}
			n, err := b64.Decode(decoded[:], quartet[:])
			if err != nil {
				return nil, omemoError(omemoMalformed, name.Local, "invalid base64")
			}
			if n > limit-total {
				return nil, omemoError(omemoTooLarge, name.Local, "decoded byte limit")
			}
			total += n
			if keep {
				out = append(out, decoded[:n]...)
			}
			nq, padded = 0, n < len(decoded)
		}
	}
	if nq != 0 || total == 0 {
		return nil, omemoError(omemoMalformed, name.Local, "expected nonempty padded base64")
	}
	return out, nil
}

func omemoXMLSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

func omemoAttrs(elem xml.StartElement, allowed ...string) error {
	if len(elem.Attr) > maxOMEMOAttrs {
		return omemoError(omemoTooLarge, elem.Name.Local, "too many attributes")
	}
	for i, attr := range elem.Attr {
		for _, prev := range elem.Attr[:i] {
			if attr.Name == prev.Name {
				return omemoError(omemoDuplicate, elem.Name.Local, "attribute")
			}
		}
		if attr.Name.Space == "xmlns" || attr.Name == (xml.Name{Local: "xmlns"}) {
			continue // declarations retained by encoding/xml, not protocol attributes
		}
		if attr.Name.Space != "" {
			return omemoError(omemoWrongNamespace, elem.Name.Local, "protocol attributes must be unqualified")
		}
		found := false
		for _, name := range allowed {
			found = found || attr.Name.Local == name
		}
		if !found {
			return omemoError(omemoMalformed, elem.Name.Local, "unexpected attribute")
		}
	}
	return nil
}

func omemoID(elem xml.StartElement, attrName, field string) (uint32, error) {
	for _, attr := range elem.Attr {
		if attr.Name != (xml.Name{Local: attrName}) {
			continue
		}
		if s := attr.Value; len(s) > 0 && len(s) <= 10 {
			if n, err := strconv.ParseUint(s, 10, 31); err == nil && n != 0 {
				return uint32(n), nil
			}
		}
		return 0, omemoError(omemoMalformed, field, "expected positive int31")
	}
	return 0, omemoError(omemoMissing, field, "")
}
