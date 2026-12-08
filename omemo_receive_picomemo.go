//go:build picomemo && cgo

package main

/*
#cgo LDFLAGS: -lpicomemo
#include <omemo0.h>
#include <string.h>

// Until skipped-key storage is wired up, fail instead of silently losing keys.
static int reject_skip(struct omemo0Session *session,
                       const struct omemo0MessageKey *key, uint64_t count) {
    (void)session; (void)key; (void)count;
    return OMEMO0_ESTORE;
}

static void wipe(void *p, size_t n) {
    volatile unsigned char *b = p;
    while (n--) *b++ = 0;
}

// The caller owns the snapshot and only gets a successor on authenticated success.
static int receive_text(const uint8_t *device, size_t devn,
                        const uint8_t *prior, size_t priorn,
                        const uint8_t *peer,
                        const uint8_t *wrapped, size_t wrapn, bool prekey,
                        const uint8_t *iv, const uint8_t *payload, size_t payloadn,
                        uint8_t *plaintext, uint8_t *next, size_t *nextn) {
    struct omemo0Store store = {0};
    struct omemo0Session session = {0};
    uint8_t key[OMEMO0_KEYSIZE] = {0};
    size_t kn = sizeof key;
    int status = OMEMO0_ESTATE;
    omemo0SetCallbacks(NULL, reject_skip, NULL);
    if (omemo0DeserializeStore(device, devn, &store) || !store.init) goto finish;
    if (priorn && omemo0DeserializeSession(prior, priorn, &session)) goto finish;
    status = OMEMO0_ECORRUPT;
    if (omemo0DecryptKey(&session, &store, key, &kn, prekey, wrapped, wrapn)) goto finish;
    if (memcmp(session.remoteidentity, peer, sizeof session.remoteidentity)) goto finish;
    if (kn != sizeof key || omemo0DecryptMessage(plaintext, key, kn, iv, payload, payloadn)) goto finish;
    status = OMEMO0_ESTATE;
    size_t need = omemo0GetSerializedSessionSize(&session);
    if (!need || need > *nextn) goto finish;
    omemo0SerializeSession(next, &session);
    *nextn = need;
    status = 0;
finish:
    wipe(key, sizeof key);
    wipe(&session, sizeof session);
    wipe(&store, sizeof store);
    if (status) wipe(plaintext, payloadn);
    return status;
}
*/
import "C"

import (
	"errors"
	"sync"
	"unicode/utf8"
	"unsafe"
)

const (
	maxLegacyDeviceState  = 24 << 10
	maxLegacySessionState = 4 << 10
)

// Picomemo's callback configuration is process-global. All calls to its
// backend must stay under this lock.
var legacyCryptoMu sync.Mutex

func omemoCPtr(b []byte) *C.uint8_t {
	return (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(b)))
}

// decryptLegacyText is deliberately not a listener or state store. peer is an
// already-verified, bare 32-byte identity key, not a key from this stanza.
// The caller must bind that identity to the verified sender and device ID.
func decryptLegacyText(device, prior []byte, peer [32]byte, env legacyOMEMOEnvelope) ([]byte, []byte, error) {
	if len(device) == 0 || len(device) > maxLegacyDeviceState || len(prior) > maxLegacySessionState ||
		peer == ([32]byte{}) || len(env.Key) == 0 || len(env.Key) > maxOMEMOKey ||
		len(env.Payload) == 0 || len(env.Payload) > maxOMEMOPayload {
		return nil, nil, errors.New("legacy OMEMO: invalid receive input")
	}
	plain := make([]byte, len(env.Payload))
	next := make([]byte, maxLegacySessionState)
	n := C.size_t(len(next))
	legacyCryptoMu.Lock()
	rc := C.receive_text(omemoCPtr(device), C.size_t(len(device)), omemoCPtr(prior), C.size_t(len(prior)),
		omemoCPtr(peer[:]), omemoCPtr(env.Key), C.size_t(len(env.Key)), C.bool(env.PreKey),
		omemoCPtr(env.IV[:]), omemoCPtr(env.Payload), C.size_t(len(env.Payload)), omemoCPtr(plain), omemoCPtr(next), &n)
	legacyCryptoMu.Unlock()
	if rc != 0 || !utf8.Valid(plain) {
		clear(plain)
		clear(next)
		return nil, nil, errors.New("legacy OMEMO: message or trusted session could not be verified")
	}
	return plain, next[:int(n):int(n)], nil
}
