package crypto

import (
	"errors"
	"io"
)

// StreamReader reads from an underlying source delivering encrypted
// Deezer audio bytes, applying the "1-of-3" Blowfish-CBC decrypt
// pattern: for every 6144-byte slab (3 × 2048), the first 2048 bytes
// are decrypted and the remaining 4096 pass through unchanged. The
// final partial slab is handled the same way — if it has at least
// 2048 bytes, its first 2048 are decrypted and the tail is passed
// through; otherwise the whole tail passes through.
type StreamReader struct {
	src io.Reader
	key []byte

	// in buffers raw bytes that haven't yet been processed into a
	// full slab. out holds processed bytes ready to hand to callers.
	in  []byte
	out []byte
	eof bool
}

// NewStreamReader returns a reader that yields plaintext audio bytes.
// key must come from BlowfishKey(trackID).
func NewStreamReader(src io.Reader, key []byte) *StreamReader {
	return &StreamReader{src: src, key: key}
}

const slabSize = 2048 * 3

func (r *StreamReader) Read(p []byte) (int, error) {
	// Refill output buffer until we have something to give the caller
	// (or we hit EOF).
	for len(r.out) == 0 && !r.eof {
		if err := r.fill(); err != nil {
			if errors.Is(err, io.EOF) {
				r.eof = true
				if flushErr := r.flush(); flushErr != nil {
					return 0, flushErr
				}
				break
			}
			return 0, err
		}
	}
	if len(r.out) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.out)
	r.out = r.out[n:]
	return n, nil
}

// fill reads from src and, when at least one full 6144-byte slab is
// available, decrypts the first 2048 of that slab and copies the rest.
func (r *StreamReader) fill() error {
	// Read enough to hold a full slab. 16 KiB is comfortable.
	buf := make([]byte, 16*1024)
	n, err := r.src.Read(buf)
	if n > 0 {
		r.in = append(r.in, buf[:n]...)
	}
	for len(r.in) >= slabSize {
		dec, derr := DecryptBlowfishBlock(r.in[:2048], r.key)
		if derr != nil {
			return derr
		}
		r.out = append(r.out, dec...)
		r.out = append(r.out, r.in[2048:slabSize]...)
		r.in = r.in[slabSize:]
	}
	return err
}

// flush processes any leftover bytes after EOF.
func (r *StreamReader) flush() error {
	if len(r.in) >= 2048 {
		dec, err := DecryptBlowfishBlock(r.in[:2048], r.key)
		if err != nil {
			return err
		}
		r.out = append(r.out, dec...)
		r.out = append(r.out, r.in[2048:]...)
	} else {
		r.out = append(r.out, r.in...)
	}
	r.in = nil
	return nil
}
