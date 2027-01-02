package desktop

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"sync/atomic"
)

// lock shuts what goes through the Hub, so that what lies between the two ends passes on
// something it cannot read. The keys are made for one visit and never leave their end.
type lock struct {
	out, in cipher.AEAD
	n       atomic.Uint64
	heard   uint64
}

var errSealed = errors.New("this was not shut for here")

// meet answers the key of a page with one of its own.
func meet(theirs []byte) (*lock, []byte, error) {
	far, err := ecdh.P256().NewPublicKey(theirs)
	if err != nil {
		return nil, nil, err
	}
	mine, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	shared, err := mine.ECDH(far)
	if err != nil {
		return nil, nil, err
	}
	near := mine.PublicKey().Bytes()
	l := &lock{}
	for _, way := range []struct {
		name string
		to   *cipher.AEAD
	}{{"to the page", &l.out}, {"to the device", &l.in}} {
		key, err := hkdf.Key(sha256.New, shared, append(append([]byte{}, theirs...), near...), "alex desktop "+way.name, 32)
		if err != nil {
			return nil, nil, err
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, nil, err
		}
		if *way.to, err = cipher.NewGCM(block); err != nil {
			return nil, nil, err
		}
	}
	return l, near, nil
}

// Every message has a number, which is its nonce. It goes along in the open.
const numberLong = 8

func nonce(number []byte) []byte { return append(make([]byte, 4, 12), number...) }

func (l *lock) shut(what []byte) []byte {
	out := make([]byte, numberLong, numberLong+len(what)+16)
	binary.BigEndian.PutUint64(out, l.n.Add(1))
	return l.out.Seal(out, nonce(out[:numberLong]), what, nil)
}

// open takes each message once and in order. It is called from one place at a time.
func (l *lock) open(sealed []byte) ([]byte, error) {
	if len(sealed) < numberLong {
		return nil, errSealed
	}
	n := binary.BigEndian.Uint64(sealed)
	if n <= l.heard {
		return nil, errSealed
	}
	what, err := l.in.Open(nil, nonce(sealed[:numberLong]), sealed[numberLong:], nil)
	if err != nil {
		return nil, errSealed
	}
	l.heard = n
	return what, nil
}
