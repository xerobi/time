// Package keysync shares chronyd's NTS cookie keys between nodes so a client
// can fetch cookies from one node and use them against any other.
//
// The key file never leaves a node unencrypted: it is sealed with AES-256-GCM
// under a key derived from TIME_SYNC_SECRET, so the storage backend (a bucket,
// a shared volume) only ever sees ciphertext and needs no trust.
package keysync

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
)

const magic = "XTK1"

// deriveKey is HKDF-SHA256 (RFC 5869) with a fixed zero salt and a
// purpose-binding info string, producing one 32-byte AES key.
func deriveKey(secret string) []byte {
	salt := make([]byte, sha256.Size)
	ext := hmac.New(sha256.New, salt)
	ext.Write([]byte(secret))
	prk := ext.Sum(nil)

	exp := hmac.New(sha256.New, prk)
	exp.Write([]byte("xerobi/time keysync v1 aes-256-gcm"))
	exp.Write([]byte{0x01})
	return exp.Sum(nil)
}

func newGCM(secret string) (cipher.AEAD, error) {
	block, err := aes.NewCipher(deriveKey(secret))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Seal encrypts and authenticates plaintext.
func Seal(secret string, plaintext []byte) ([]byte, error) {
	g, err := newGCM(secret)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := append([]byte(magic), nonce...)
	return g.Seal(out, nonce, plaintext, []byte(magic)), nil
}

// ErrBadSecret means the blob is authentic-looking but failed decryption.
var ErrBadSecret = errors.New("cannot decrypt shared NTS keys: wrong TIME_SYNC_SECRET, or the data is corrupt")

// Open reverses Seal.
func Open(secret string, blob []byte) ([]byte, error) {
	g, err := newGCM(secret)
	if err != nil {
		return nil, err
	}
	if len(blob) < len(magic)+g.NonceSize()+g.Overhead() || string(blob[:len(magic)]) != magic {
		return nil, fmt.Errorf("not a shared NTS key blob (unexpected format)")
	}
	nonce := blob[len(magic) : len(magic)+g.NonceSize()]
	pt, err := g.Open(nil, nonce, blob[len(magic)+g.NonceSize():], []byte(magic))
	if err != nil {
		return nil, ErrBadSecret
	}
	return pt, nil
}
