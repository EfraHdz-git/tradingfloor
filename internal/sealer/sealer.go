// Package sealer encrypts secrets at rest (users' broker credentials) with
// AES-256-GCM, using a key derived (HKDF) from a master key kept in Secret
// Manager. Each value is bound to its purpose (additional data), e.g.
// "broker:<user>:<account>", so a sealed value copied to another row does not
// open. Sealed values carry the key id, so the master key can be rotated.
// Adapted from Owlid's hub secrets.
package sealer

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

type Sealer struct {
	keys    map[string][]byte // key id -> AES key
	current string
}

// New builds a sealer from base64 master keys; the first is used to seal, all
// can open (pass old keys after a rotation).
func New(masterKeysB64 ...string) (*Sealer, error) {
	s := &Sealer{keys: map[string][]byte{}}
	for i, mk := range masterKeysB64 {
		master, err := base64.StdEncoding.DecodeString(strings.TrimSpace(mk))
		if err != nil || len(master) < 32 {
			return nil, errors.New("master key must be at least 32 random bytes, base64-encoded")
		}
		key, err := hkdf.Key(sha256.New, master, nil, "tradingbud-credentials-v1", 32)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(key)
		id := hex.EncodeToString(sum[:4])
		s.keys[id] = key
		if i == 0 {
			s.current = id
		}
	}
	if s.current == "" {
		return nil, errors.New("no master key")
	}
	return s, nil
}

// NewMasterKey returns a fresh random master key (base64).
func NewMasterKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

func gcm(key []byte) cipher.AEAD {
	block, _ := aes.NewCipher(key)
	g, _ := cipher.NewGCM(block)
	return g
}

// Seal encrypts plain for purpose. Output: "<key id>:<base64(nonce|ciphertext)>".
func (s *Sealer) Seal(plain []byte, purpose string) string {
	g := gcm(s.keys[s.current])
	nonce := make([]byte, g.NonceSize())
	_, _ = rand.Read(nonce)
	return s.current + ":" + base64.StdEncoding.EncodeToString(g.Seal(nonce, nonce, plain, []byte(purpose)))
}

var ErrOpen = errors.New("sealed value does not open (wrong key or purpose)")

func (s *Sealer) Open(sealed, purpose string) ([]byte, error) {
	id, body, ok := strings.Cut(sealed, ":")
	key, known := s.keys[id]
	if !ok || !known {
		return nil, fmt.Errorf("%w: unknown key id", ErrOpen)
	}
	data, err := base64.StdEncoding.DecodeString(body)
	g := gcm(key)
	if err != nil || len(data) < g.NonceSize() {
		return nil, ErrOpen
	}
	plain, err := g.Open(nil, data[:g.NonceSize()], data[g.NonceSize():], []byte(purpose))
	if err != nil {
		return nil, ErrOpen
	}
	return plain, nil
}
