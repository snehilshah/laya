package crypto

import (
	"bytes"
	"crypto/cipher"
	"encoding/hex"
	"io"
	"testing"

	"golang.org/x/crypto/blowfish"
)

// Test vectors generated against deemix-js (deemix/utils/crypto.js)
// running under Node. See /tmp/deemix_vectors.js — values are
// pinned here so any future drift surfaces as a test failure.

func TestBlowfishKey_DeemixJSVector(t *testing.T) {
	got := BlowfishKey("3135556")
	want, _ := hex.DecodeString("6c6c666b39662c37652575603c643439")
	if !bytes.Equal(got, want) {
		t.Fatalf("BlowfishKey(\"3135556\") = %x, want %x", got, want)
	}
	if len(got) != 16 {
		t.Fatalf("length = %d, want 16", len(got))
	}
}

func TestEncryptStreamPath_DeemixJSVector(t *testing.T) {
	got, err := EncryptStreamPath(
		"3135556",
		"abcdef0123456789abcdef0123456789",
		"1",
		"MP3_128",
	)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	const want = "88e7beb59869786e50d2ea717b7854726fe27ce36328dbfb9b0b14fb625b36089624faabf956fa431d1a1671445d3fc5f5a63864a8f122d36f53a0531b912c75a14e182233c1534ca10e8487ed70424f12a3bf6e8d39cc93fb6c3719c68fbb77"
	if got != want {
		t.Fatalf("EncryptStreamPath mismatch:\n got:  %s\n want: %s", got, want)
	}
}

// TestBlowfishRoundTrip verifies our DecryptBlowfishBlock inverts a
// CBC encryption done with the same key + IV. Acts as a regression
// guard: if x/crypto/blowfish's behavior ever changes we'd notice.
func TestBlowfishRoundTrip(t *testing.T) {
	key := BlowfishKey("3135556")
	plain := make([]byte, 2048)
	// Recognizable pattern at the start.
	copy(plain, []byte("Hello, Deezer!!\x00"))

	c, err := blowfish.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	enc := cipher.NewCBCEncrypter(c, BlowfishStreamIV)
	cipherText := make([]byte, 2048)
	enc.CryptBlocks(cipherText, plain)

	got, err := DecryptBlowfishBlock(cipherText, key)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypt did not invert encrypt; first 32 bytes:\n got:  %x\n want: %x", got[:32], plain[:32])
	}
}

// TestStreamReader_OneOfThreePattern exercises the 1-of-3 decrypt
// pattern: feed two full 6144-byte slabs + a tail. First 2048 bytes
// of each slab are encrypted Blowfish-CBC, remaining 4096 pass
// through unchanged. Then verify the reader yields the original
// plaintext.
func TestStreamReader_OneOfThreePattern(t *testing.T) {
	key := BlowfishKey("3135556")
	c, err := blowfish.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}

	// Build a "wire stream": two slabs + a 1024-byte tail.
	wire := bytes.Buffer{}
	plainAll := bytes.Buffer{}

	addSlab := func(slabIdx int) {
		plain := make([]byte, 6144)
		// Plaintext pattern so each byte is predictable.
		for i := range plain {
			plain[i] = byte((slabIdx*6144 + i) & 0xFF)
		}
		plainAll.Write(plain)

		// First 2048 bytes get encrypted on the wire.
		ct := make([]byte, 2048)
		enc := cipher.NewCBCEncrypter(c, BlowfishStreamIV)
		enc.CryptBlocks(ct, plain[:2048])
		wire.Write(ct)
		wire.Write(plain[2048:]) // tail of slab unchanged
	}
	addSlab(0)
	addSlab(1)

	// Tail < 2048 bytes — passes through.
	tail := make([]byte, 1024)
	for i := range tail {
		tail[i] = byte((2*6144 + i) & 0xFF)
	}
	plainAll.Write(tail)
	wire.Write(tail)

	r := NewStreamReader(&wire, key)
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plainAll.Bytes()) {
		t.Fatalf("plaintext mismatch:\n got len=%d first16=%x\n want len=%d first16=%x",
			len(got), firstN(got, 16), plainAll.Len(), firstN(plainAll.Bytes(), 16))
	}
}

func firstN(b []byte, n int) []byte {
	if len(b) < n {
		return b
	}
	return b[:n]
}
