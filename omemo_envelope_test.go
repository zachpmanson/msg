package main

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"strconv"
	"strings"
	"testing"
)

const (
	omemoTestKey     = `<key rid="42">a2V5</key>`
	omemoTestIV      = `<iv>AAECAwQFBgcICQoL</iv>`
	omemoTestPayload = `<payload>eA==</payload>`
	omemoTestHeader  = `<header sid="988349631">` + omemoTestKey + omemoTestIV + `</header>`
)

func omemoTestEncrypted(content string) string {
	return `<encrypted xmlns="eu.siacs.conversations.axolotl">` + content + `</encrypted>`
}

func omemoTestChildren(t *testing.T, content string) []xml.Token {
	t.Helper()
	_, children := messageChildren(t, `<message xmlns="jabber:client" type="groupchat">`+content+`</message>`)
	return children
}

func TestDecodeLegacyOMEMOEnvelope(t *testing.T) {
	// Legacy wire shape as emitted by Conversations, with synthetic bytes.
	// Prefixes and wrapping must not change the decoded envelope.
	const encrypted = `<o:encrypted xmlns:o="eu.siacs.conversations.axolotl">
		<o:header sid="2147483647">
			<o:key rid="2">b3RoZXI=</o:key>
			<o:key rid="2147483647" prekey="true"> a2<![CDATA[V5]]>
			</o:key>
			<o:iv>AAECAwQFBgcICQoL</o:iv>
		</o:header>
		<o:payload>eA==</o:payload>
	</o:encrypted>`
	children := omemoTestChildren(t, `<body>Can't decrypt this message</body>`+encrypted+
		`<thread parent="previous">  room&amp;<![CDATA[thread]]>&#xD; 雪 `+"\n"+`</thread>`+
		`<extension xmlns="urn:test"><thread>not the outer thread</thread></extension>`)
	got, err := decodeLegacyOMEMOEnvelope(children, maxOMEMODeviceID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SID != maxOMEMODeviceID || got.RID != maxOMEMODeviceID || !got.PreKey || string(got.Key) != "key" ||
		got.IV != [12]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11} || string(got.Payload) != "x" ||
		!got.HasThread || got.Thread != "  room&thread\r 雪 \n" {
		t.Fatalf("decoded envelope = %+v", got)
	}
}

func TestDecodeLegacyOMEMOEnvelopeThreadPresenceAndPreKey(t *testing.T) {
	for _, tc := range []struct {
		name, thread, wantThread, flag string
		hasThread, prekey              bool
	}{
		{name: "absent", thread: `<extension><thread>ignored</thread></extension>`},
		{name: "empty", thread: `<thread/>`, flag: ` prekey="false"`, hasThread: true},
		{name: "whitespace", thread: "<thread> \t </thread>", wantThread: " \t ", flag: ` prekey="0"`, hasThread: true},
		{name: "numeric true", flag: ` prekey="1"`, prekey: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Matching RIDs must be unique; other RIDs can collide across bare JIDs.
			header := `<header sid="1"><key rid="9">YQ==</key><key rid="9">Yg==</key><key rid="42"` + tc.flag + `>a2V5</key>` + omemoTestIV + `</header>`
			got, err := decodeLegacyOMEMOEnvelope(omemoTestChildren(t, tc.thread+omemoTestEncrypted(header+omemoTestPayload)), 42)
			if err != nil || got.HasThread != tc.hasThread || got.Thread != tc.wantThread || got.PreKey != tc.prekey || string(got.Key) != "key" {
				t.Fatalf("decoded envelope = %+v, %v", got, err)
			}
		})
	}
}

func TestDecodeLegacyOMEMOEnvelopeRejectsInvalid(t *testing.T) {
	enc := omemoTestEncrypted(omemoTestHeader + omemoTestPayload)
	replace := func(old, next string) string { return strings.Replace(enc, old, next, 1) }
	for _, tc := range []struct {
		name, raw, field string
		kind             omemoEnvelopeErrorKind
	}{
		{"body only", `<body>fallback</body>`, "encrypted", omemoMissing},
		{"nested encrypted", `<x>` + enc + `</x>`, "encrypted", omemoMissing},
		{"modern namespace", replace(legacyOMEMONS, "urn:xmpp:omemo:2"), "encrypted", omemoWrongNamespace},
		{"namespace absent", replace(` xmlns="`+legacyOMEMONS+`"`, ""), "encrypted", omemoWrongNamespace},
		{"duplicate encrypted", enc + enc, "encrypted", omemoDuplicate},
		{"wrong thread namespace", enc + `<thread xmlns="urn:wrong">x</thread>`, "thread", omemoWrongNamespace},
		{"duplicate empty threads", enc + `<thread/><thread/>`, "thread", omemoDuplicate},
		{"nested thread markup", enc + `<thread>foo<x/>bar</thread>`, "thread", omemoMalformed},
		{"missing header", replace(omemoTestHeader, ""), "header", omemoMissing},
		{"duplicate header", replace(omemoTestHeader, omemoTestHeader+omemoTestHeader), "header", omemoDuplicate},
		{"wrong header namespace", replace(`<header `, `<header xmlns="" `), "encrypted", omemoWrongNamespace},
		{"nested header", replace(omemoTestHeader, `<wrapper>`+omemoTestHeader+`</wrapper>`), "encrypted", omemoMalformed},
		{"mixed header content", replace(omemoTestKey, `x`+omemoTestKey), "header", omemoMalformed},
		{"missing sid", replace(` sid="988349631"`, ""), "header/@sid", omemoMissing},
		{"duplicate sid attribute", replace(` sid="988349631"`, ` sid="1" sid="2"`), "header", omemoDuplicate},
		{"namespaced sid", replace(` sid="988349631"`, ` xmlns:a="urn:a" a:sid="1"`), "header", omemoWrongNamespace},
		{"zero sid", replace("988349631", "0"), "header/@sid", omemoMalformed},
		{"sid beyond int31", replace("988349631", "2147483648"), "header/@sid", omemoMalformed},
		{"key absent", replace(omemoTestKey, ""), "key/@rid", omemoWrongRecipient},
		{"wrong rid", `<body>fallback</body>` + replace(`rid="42"`, `rid="41"`), "key/@rid", omemoWrongRecipient},
		{"missing rid", replace(` rid="42"`, ""), "key/@rid", omemoMissing},
		{"signed rid", replace(`rid="42"`, `rid="+42"`), "key/@rid", omemoMalformed},
		{"negative rid", replace(`rid="42"`, `rid="-42"`), "key/@rid", omemoMalformed},
		{"rid beyond uint32", replace(`rid="42"`, `rid="4294967296"`), "key/@rid", omemoMalformed},
		{"duplicate selected key", replace(omemoTestKey, omemoTestKey+`<key rid="042">Yg==</key>`), "key/@rid", omemoDuplicate},
		{"wrong key namespace", replace(`<key `, `<key xmlns="urn:wrong" `), "header", omemoWrongNamespace},
		{"invalid prekey", replace(`rid="42"`, `rid="42" prekey="yes"`), "key/@prekey", omemoMalformed},
		{"duplicate prekey", replace(`rid="42"`, `rid="42" prekey="false" prekey="true"`), "key", omemoDuplicate},
		{"empty key", replace("a2V5", ""), "key", omemoMalformed},
		{"bad other key", replace(omemoTestKey, `<key rid="9">%%%!</key>`+omemoTestKey), "key", omemoMalformed},
		{"nested key text", replace("a2V5", `a2<x/>V5`), "key", omemoMalformed},
		{"missing iv", replace(omemoTestIV, ""), "iv", omemoMissing},
		{"duplicate iv", replace(omemoTestIV, omemoTestIV+omemoTestIV), "iv", omemoDuplicate},
		{"wrong iv namespace", replace(`<iv>`, `<iv xmlns="">`), "header", omemoWrongNamespace},
		{"short iv", replace("AAECAwQFBgcICQoL", "eA=="), "iv", omemoMalformed},
		{"long iv", replace("AAECAwQFBgcICQoL", "AAECAwQFBgcICQoLDA=="), "iv", omemoTooLarge},
		{"key transport not text", replace(omemoTestPayload, ""), "payload", omemoMissing},
		{"duplicate payload", replace(omemoTestPayload, omemoTestPayload+omemoTestPayload), "payload", omemoDuplicate},
		{"wrong payload namespace", replace(`<payload>`, `<payload xmlns="urn:wrong">`), "encrypted", omemoWrongNamespace},
		{"invalid base64", replace("eA==", "e!=="), "payload", omemoMalformed},
		{"noncanonical base64", replace("eA==", "eB=="), "payload", omemoMalformed},
		{"data after base64 padding", replace("eA==", "eA==eA=="), "payload", omemoMalformed},
		{"empty payload", replace("eA==", ""), "payload", omemoMalformed},
		{"nested payload", replace("eA==", "<payload>eA==</payload>"), "payload", omemoMalformed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decodeLegacyOMEMOEnvelope(omemoTestChildren(t, tc.raw), 42)
			checkOMEMOError(t, got, err, tc.kind, tc.field)
		})
	}
}

func TestDecodeLegacyOMEMOEnvelopeLimits(t *testing.T) {
	oversize := func(n int) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xA5}, n)) }
	enc := omemoTestEncrypted(omemoTestHeader + omemoTestPayload)
	for _, tc := range []struct{ name, raw, field string }{
		{"decoded key", strings.Replace(enc, "a2V5", oversize(maxOMEMOKey+1), 1), "key"},
		{"decoded payload", strings.Replace(enc, "eA==", oversize(maxOMEMOPayload+1), 1), "payload"},
		{"encoded whitespace", strings.Replace(enc, "AAECAwQFBgcICQoL", strings.Repeat(" ", 33), 1), "iv"},
		{"split thread bytes", enc + `<thread>` + strings.Repeat("x", maxOMEMOThread-1) + `<![CDATA[é]]></thread>`, "thread"},
		{"recipient count", strings.Replace(enc, omemoTestIV, strings.Repeat(`<key rid="9">YQ==</key>`, maxOMEMOKeys)+omemoTestIV, 1), "key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decodeLegacyOMEMOEnvelope(omemoTestChildren(t, tc.raw), 42)
			checkOMEMOError(t, got, err, omemoTooLarge, tc.field)
		})
	}
	raw := strings.Replace(enc, "eA==", oversize(maxOMEMOPayload), 1) + `<thread>` + strings.Repeat("x", maxOMEMOThread) + `</thread>`
	got, err := decodeLegacyOMEMOEnvelope(omemoTestChildren(t, raw), 42)
	if err != nil || len(got.Payload) != maxOMEMOPayload || len(got.Thread) != maxOMEMOThread {
		t.Fatalf("exact limit: payload and thread lengths = %d, %d; err = %v", len(got.Payload), len(got.Thread), err)
	}
}

func TestDecodeLegacyOMEMOEnvelopeMalformedTokens(t *testing.T) {
	children := omemoTestChildren(t, omemoTestEncrypted(omemoTestHeader+omemoTestPayload))
	got, err := decodeLegacyOMEMOEnvelope(children[:len(children)-1], 42)
	checkOMEMOError(t, got, err, omemoMalformed, "encrypted")
	children[len(children)-2] = xml.EndElement{Name: xml.Name{Space: legacyOMEMONS, Local: "iv"}}
	got, err = decodeLegacyOMEMOEnvelope(children, 42)
	checkOMEMOError(t, got, err, omemoMalformed, "payload")
	for _, rid := range []uint32{0, maxOMEMODeviceID + 1} {
		t.Run(strconv.FormatUint(uint64(rid), 10), func(t *testing.T) {
			got, err := decodeLegacyOMEMOEnvelope(nil, rid)
			checkOMEMOError(t, got, err, omemoMalformed, "recipient ID")
		})
	}
}

func checkOMEMOError(t *testing.T, got legacyOMEMOEnvelope, err error, kind omemoEnvelopeErrorKind, field string) {
	t.Helper()
	var decodeErr *omemoEnvelopeError
	if !errors.As(err, &decodeErr) || decodeErr.Kind != kind || decodeErr.Field != field {
		t.Fatalf("error = %v, want %s at %s", err, kind, field)
	}
	if got.SID != 0 || got.RID != 0 || got.PreKey || got.Key != nil || got.IV != [12]byte{} || got.Payload != nil || got.HasThread || got.Thread != "" {
		t.Fatalf("failed decode returned partial envelope: %+v", got)
	}
}
