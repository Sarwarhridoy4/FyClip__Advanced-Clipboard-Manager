// File: internal/clipboard/streamcrypto.go
package clipboard

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Chunked AES-256-GCM streaming encryption (Phase 3): the history
// save path marshals JSON → gzip → encrypt → file as a stream, so
// peak memory is one chunk instead of several whole-history copies.
//
// Format:
//   header: "FCLIPENC" || 0x01
//   chunks: uint32be(ctLen) || nonce(12) || ct(ctLen, incl. 16B tag)
// Plaintext chunks are at most streamChunkSize; EOF ends the stream
// (no terminator chunk). Storage.Load detects the header and uses
// this path; files without it use the legacy single-shot format.
const (
	streamChunkSize = 64 * 1024
	streamVersion   = 0x01
)

var streamMagic = []byte("FCLIPENC")

var streamHeader = append(append([]byte{}, streamMagic...), streamVersion)

const streamHeaderSize = 9

var (
	errStreamFormat    = errors.New("invalid encrypted stream format")
	errStreamTruncated = errors.New("encrypted stream truncated")
)

func newStreamAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func writeFull(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}

// encryptWriter writes header + GCM chunks to the underlying writer.
type encryptWriter struct {
	w          io.Writer
	gcm        cipher.AEAD
	buf        []byte
	wroteChunk bool
	closed     bool
	err        error
}

func newEncryptWriter(w io.Writer, key []byte) (*encryptWriter, error) {
	gcm, err := newStreamAEAD(key)
	if err != nil {
		return nil, err
	}
	e := &encryptWriter{w: w, gcm: gcm}
	if err := writeFull(w, streamHeader); err != nil {
		return nil, fmt.Errorf("failed to write encryption header: %w", err)
	}
	return e, nil
}

func (e *encryptWriter) flushChunk() error {
	nonce := make([]byte, e.gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	ct := e.gcm.Seal(nil, nonce, e.buf, nil)
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(ct)))
	if err := writeFull(e.w, lenBuf[:]); err != nil {
		return err
	}
	if err := writeFull(e.w, nonce); err != nil {
		return err
	}
	if err := writeFull(e.w, ct); err != nil {
		return err
	}
	e.buf = e.buf[:0]
	e.wroteChunk = true
	return nil
}

func (e *encryptWriter) Write(p []byte) (int, error) {
	if e.err != nil {
		return 0, e.err
	}
	if e.closed {
		return 0, errors.New("write on closed encryptWriter")
	}
	total := len(p)
	for len(p) > 0 {
		space := streamChunkSize - len(e.buf)
		take := space
		if len(p) < take {
			take = len(p)
		}
		e.buf = append(e.buf, p[:take]...)
		p = p[take:]
		if len(e.buf) == streamChunkSize {
			if err := e.flushChunk(); err != nil {
				e.err = err
				return total - len(p), err
			}
		}
	}
	return total, nil
}

// Close flushes the final (possibly empty) chunk. An empty
// plaintext still produces one chunk so a truncated stream is
// distinguishable from an empty one.
func (e *encryptWriter) Close() error {
	if e.closed {
		return e.err
	}
	e.closed = true
	if e.err != nil {
		return e.err
	}
	if len(e.buf) > 0 || !e.wroteChunk {
		if err := e.flushChunk(); err != nil {
			e.err = err
			return err
		}
	}
	return nil
}

// decryptReader reads and verifies GCM chunks. The header must
// already be verified by the caller (see newDecryptReader, which
// does verify it when constructed directly).
type decryptReader struct {
	r     io.Reader
	gcm   cipher.AEAD
	plain []byte
	off   int
	eof   bool
	err   error
}

func newDecryptReader(r io.Reader, key []byte) (*decryptReader, error) {
	gcm, err := newStreamAEAD(key)
	if err != nil {
		return nil, err
	}
	hdr := make([]byte, streamHeaderSize)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return nil, fmt.Errorf("%w: truncated header", errStreamTruncated)
	}
	if string(hdr[:len(streamMagic)]) != string(streamMagic) || hdr[len(streamMagic)] != streamVersion {
		return nil, errStreamFormat
	}
	return &decryptReader{r: r, gcm: gcm}, nil
}

func (d *decryptReader) readChunk() error {
	var lenBuf [4]byte
	if _, err := io.ReadFull(d.r, lenBuf[:]); err != nil {
		if err == io.EOF {
			return io.EOF // clean end at a chunk boundary
		}
		return fmt.Errorf("%w: chunk header: %v", errStreamTruncated, err)
	}
	ctLen := binary.BigEndian.Uint32(lenBuf[:])
	if ctLen > uint32(streamChunkSize+d.gcm.Overhead()) {
		return fmt.Errorf("%w: chunk too large (%d bytes)", errStreamFormat, ctLen)
	}
	raw := make([]byte, d.gcm.NonceSize()+int(ctLen))
	if _, err := io.ReadFull(d.r, raw); err != nil {
		return fmt.Errorf("%w: chunk body: %v", errStreamTruncated, err)
	}
	pt, err := d.gcm.Open(nil, raw[:d.gcm.NonceSize()], raw[d.gcm.NonceSize():], nil)
	if err != nil {
		return fmt.Errorf("chunk authentication failed: %w", err)
	}
	d.plain = pt
	d.off = 0
	return nil
}

func (d *decryptReader) Read(p []byte) (int, error) {
	if d.err != nil {
		return 0, d.err
	}
	for d.off >= len(d.plain) {
		if d.eof {
			return 0, io.EOF
		}
		if err := d.readChunk(); err != nil {
			if err == io.EOF {
				d.eof = true
				return 0, io.EOF
			}
			d.err = err
			return 0, err
		}
	}
	n := copy(p, d.plain[d.off:])
	d.off += n
	return n, nil
}

// limitedCounterReader caps the bytes yielded and records whether
// the cap was exceeded, so streaming Load can enforce the same
// decompressed-size limit the legacy whole-buffer path had.
type limitedCounterReader struct {
	r         io.Reader
	remaining int64
	exceeded  bool
}

func (l *limitedCounterReader) Read(p []byte) (int, error) {
	if l.remaining <= 0 {
		l.exceeded = true
		return 0, io.EOF
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	return n, err
}
