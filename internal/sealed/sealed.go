// Package sealed encrypts secrets that the server has to read again, so that a
// copy of the database alone doesn't reveal them.
package sealed

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
)

// Key encrypts and decrypts. A nil Key means that none is set.
type Key struct{ aead cipher.AEAD }

// ErrOpen means that the key is another one, or that the value was changed or
// belongs somewhere else.
var ErrOpen = errors.New("the encryption key doesn't fit this secret")

// version is the first byte of everything sealed, in case the method changes.
const version = 1

// Read takes 32 random bytes in Base64, as from openssl rand -base64 32. Empty
// text gives a nil Key.
func Read(text string) (*Key, error) {
	if text == "" {
		return nil, nil
	}
	raw, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(raw) != 32 {
		// Never quote the text: it is a secret with a typing mistake.
		return nil, errors.New("must be 32 random bytes in Base64, as openssl rand -base64 32 writes them")
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &Key{aead: aead}, nil
}

// Seal encrypts secret. Only the same place opens it again, so that nobody who
// can change the database can use one secret in place of another.
func (k *Key) Seal(place string, secret []byte) []byte {
	return k.aead.Seal([]byte{version}, nil, secret, []byte(place))
}

// Open decrypts what Seal made for the same place.
func (k *Key) Open(place string, box []byte) ([]byte, error) {
	if len(box) == 0 || box[0] != version {
		return nil, ErrOpen
	}
	secret, err := k.aead.Open(nil, nil, box[1:], []byte(place))
	if err != nil {
		return nil, ErrOpen
	}
	return secret, nil
}
