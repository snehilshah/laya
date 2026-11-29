// Package crypto implements the two cipher primitives Deezer uses on
// the download path:
//
//   - AES-128-ECB with key "jo6aey6haid2Teih" obfuscates the CDN URL
//     path that identifies a (track, format) combination.
//
//   - Blowfish-CBC with IV [0..7] decrypts the audio stream itself.
//     The Blowfish key is derived from md5(trackID).
//
// Both ciphers run with NO padding. The block sizes are exact (AES =
// 16 bytes, Blowfish = 8). Callers must pad inputs to a multiple of
// the block size before calling, or feed only complete blocks. The
// stream decryptor is structured around the Deezer "1-of-3" pattern:
// of every 6144-byte (3 × 2048) stream chunk, only the first 2048
// bytes are Blowfish-encrypted; the rest pass through.
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"

	"golang.org/x/crypto/blowfish"
)

// URLAESKey is the constant 16-byte AES-128 key that obfuscates the
// Deezer stream URL path. Lifted verbatim from deemix-js.
var URLAESKey = []byte("jo6aey6haid2Teih")

// BlowfishStreamIV is the constant Blowfish-CBC IV (8 bytes).
var BlowfishStreamIV = []byte{0, 1, 2, 3, 4, 5, 6, 7}

// blowfishKeySecret is XOR-mixed into the per-track Blowfish key.
const blowfishKeySecret = "g4el58wc0zvf9na1"

// currency is the U+00A4 currency-sign character Deezer uses as a
// field separator in stream URL plaintext. UTF-8 encodes it as the
// two bytes 0xC2 0xA4.
const currency = "¤"

// MD5Hex returns the hex-encoded MD5 digest of s, matching deemix-js'
// `_md5(str, 'ascii')` form. Callers pass strings that are pure ASCII
// (track IDs, numeric strings) — non-ASCII input still hashes the
// UTF-8 bytes, which is fine because Deezer's only non-ASCII char
// (the ¤ separator) is also valid UTF-8.
func MD5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// BlowfishKey derives the per-track Blowfish key from a track ID.
// idMd5 := md5(trackID), then for i in 0..15:
//
//	key[i] = idMd5[i] XOR idMd5[i+16] XOR SECRET[i]
//
// The XOR is over the *hex characters* of the md5 string (not the raw
// digest bytes), because that's what deemix-js does. The result is a
// 16-byte ASCII string suitable as a Blowfish key.
func BlowfishKey(trackID string) []byte {
	idMd5 := MD5Hex(trackID) // 32 hex chars
	key := make([]byte, 16)
	for i := 0; i < 16; i++ {
		key[i] = idMd5[i] ^ idMd5[i+16] ^ blowfishKeySecret[i]
	}
	return key
}

// EncryptStreamPath builds the CDN URL path component identifying a
// (trackID, MD5origin, mediaVersion, format) tuple. Output is a hex
// string suitable for splicing into:
//
//	https://e-cdns-proxy-<md5[0]>.dzcdn.net/mobile/1/<EncryptStreamPath...>
//
// Ported from deemix-js' generateStreamPath. Care is taken to mirror
// the JS "binary string" semantics: each character contributes ONE
// byte (its low 8 bits) to the plaintext that AES-128-ECB sees. The
// only non-ASCII char here is ¤ (U+00A4) → byte 0xA4.
func EncryptStreamPath(trackID, md5Origin, mediaVersion, format string) (string, error) {
	urlPart := md5Origin + currency + format + currency + trackID + currency + mediaVersion
	// deemix-js' _md5 reads its input as Buffer.from(data, 'binary')
	// — one byte per UTF-16 code unit, low 8 bits — so we hash the
	// JS-binary form, not the UTF-8 form.
	md5val := md5HexBytes(jsBinary(urlPart))
	step2 := md5val + currency + urlPart + currency

	// JS pad uses step2.length (UTF-16 code units, ≈ runes for chars
	// in the BMP). Compute pad in JS-char terms, then emit one byte
	// per char (low 8 bits) — Buffer.from(str, 'binary') semantics.
	padded := jsBinaryWithPad(step2, 16, '.')
	enc, err := aesECBEncryptNoPad(URLAESKey, padded)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(enc), nil
}

// jsBinary returns the JS "binary" byte representation of s — one
// byte per UTF-16 code unit, taking the low 8 bits.
func jsBinary(s string) []byte {
	var out []byte
	for _, r := range s {
		if r > 0xFFFF {
			r2 := r - 0x10000
			high := 0xD800 + (r2 >> 10)
			low := 0xDC00 + (r2 & 0x3FF)
			out = append(out, byte(high&0xFF), byte(low&0xFF))
		} else {
			out = append(out, byte(r&0xFF))
		}
	}
	return out
}

// md5HexBytes is MD5Hex over raw bytes (no UTF-8 conversion).
func md5HexBytes(b []byte) string {
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:])
}

// jsBinaryWithPad converts s to its JS "binary" byte representation
// (one byte per UTF-16 code unit, low 8 bits) and appends '.' bytes
// until the length is a multiple of block.
func jsBinaryWithPad(s string, block int, padCh byte) []byte {
	out := make([]byte, 0, len(s)+block)
	for _, r := range s {
		if r > 0xFFFF {
			// Surrogate pair: two UTF-16 code units, each contributes a byte.
			r2 := r - 0x10000
			high := 0xD800 + (r2 >> 10)
			low := 0xDC00 + (r2 & 0x3FF)
			out = append(out, byte(high&0xFF), byte(low&0xFF))
		} else {
			out = append(out, byte(r&0xFF))
		}
	}
	pad := (block - (len(out) % block)) % block
	for i := 0; i < pad; i++ {
		out = append(out, padCh)
	}
	return out
}

// aesECBEncryptNoPad encrypts data with AES-128-ECB, no padding. Data
// must already be a multiple of the block size.
func aesECBEncryptNoPad(key, data []byte) ([]byte, error) {
	if len(data)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("aes-ecb: input %d bytes not multiple of %d", len(data), aes.BlockSize)
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(data))
	for i := 0; i < len(data); i += aes.BlockSize {
		b.Encrypt(out[i:i+aes.BlockSize], data[i:i+aes.BlockSize])
	}
	return out, nil
}

// ErrShortBlowfishBlock is returned when a 2048-byte chunk passed to
// DecryptBlowfishBlock is not exactly that size.
var ErrShortBlowfishBlock = errors.New("deemix/crypto: blowfish block must be 2048 bytes")

// DecryptBlowfishBlock decrypts a single 2048-byte Deezer chunk.
// Returns a new slice. Key must be 16 bytes (from BlowfishKey).
func DecryptBlowfishBlock(block, key []byte) ([]byte, error) {
	if len(block) != 2048 {
		return nil, ErrShortBlowfishBlock
	}
	c, err := blowfish.NewCipher(key)
	if err != nil {
		return nil, err
	}
	mode := cipher.NewCBCDecrypter(c, BlowfishStreamIV)
	out := make([]byte, 2048)
	mode.CryptBlocks(out, block)
	return out, nil
}
