package browser

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// Boxes opens what another device took from a browser for this one. What lies between
// the two passes on something that it cannot read.
type Boxes struct {
	mu   sync.Mutex
	keys map[string]box
}

type box struct {
	key   *ecdh.PrivateKey
	until time.Time
}

const boxFor = 3 * time.Minute

// Key is for one box. Without it soon after, or a second time, nothing opens.
func (b *Boxes) Key() ([]byte, error) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.keys == nil {
		b.keys = map[string]box{}
	}
	for name, old := range b.keys {
		if time.Now().After(old.until) {
			delete(b.keys, name)
		}
	}
	b.keys[string(key.PublicKey().Bytes())] = box{key, time.Now().Add(boxFor)}
	return key.PublicKey().Bytes(), nil
}

func lockOf(mine *ecdh.PrivateKey, theirs *ecdh.PublicKey, to, from []byte) (cipher.AEAD, error) {
	shared, err := mine.ECDH(theirs)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, shared, nil, "alex browser import\n"+string(to)+string(from), 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Seal shuts something for the device that gave the key.
func Seal(to []byte, what any) ([]byte, error) {
	theirs, err := ecdh.X25519().NewPublicKey(to)
	if err != nil {
		return nil, err
	}
	mine, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	from := mine.PublicKey().Bytes()
	lock, err := lockOf(mine, theirs, to, from)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(what)
	if err != nil {
		return nil, err
	}
	// The key is for this one message, so the nonce need not differ from any other.
	return lock.Seal(from, make([]byte, lock.NonceSize()), raw, nil), nil
}

var errBox = errors.New("this was not shut for this device, or too long ago")

// Open reads what was shut with a key from here.
func (b *Boxes) Open(key, sealed []byte, into any) error {
	b.mu.Lock()
	mine, ok := b.keys[string(key)]
	delete(b.keys, string(key))
	b.mu.Unlock()
	if !ok || time.Now().After(mine.until) || len(sealed) < 32 {
		return errBox
	}
	theirs, err := ecdh.X25519().NewPublicKey(sealed[:32])
	if err != nil {
		return errBox
	}
	lock, err := lockOf(mine.key, theirs, key, sealed[:32])
	if err != nil {
		return err
	}
	raw, err := lock.Open(nil, make([]byte, lock.NonceSize()), sealed[32:], nil)
	if err != nil {
		return errBox
	}
	return json.Unmarshal(raw, into)
}
