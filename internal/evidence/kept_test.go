package evidence

import (
	"bytes"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

// TestKept reads files of many lengths at many places, before and after a byte of them is another.
func TestKept(t *testing.T) {
	random := rand.New(rand.NewPCG(9, 10))
	for _, size := range []int{0, 1, partBytes - 1, partBytes, partBytes + 1, 3*partBytes - 7, 5 * partBytes} {
		b := make([]byte, size)
		for i := range b {
			b[i] = byte(random.Uint32())
		}
		path := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		k, err := keep("file", f)
		if err != nil || k.Size() != int64(size) || k.hash != sum(b) {
			t.Fatalf("%d bytes: %+v, %v", size, k, err)
		}
		// However the bytes come, the sums are the same.
		pieces := newTally()
		for left := b; len(left) > 0; {
			n := min(1+random.IntN(2*partBytes), len(left))
			pieces.Write(left[:n])
			left = left[n:]
		}
		if p := pieces.keep("file", f); p.hash != k.hash || p.size != k.size || len(p.parts) != len(k.parts) {
			t.Errorf("%d bytes in pieces: %+v", size, p)
		} else {
			for i := range p.parts {
				if p.parts[i] != k.parts[i] {
					t.Errorf("%d bytes in pieces: part %d differs", size, i)
				}
			}
		}
		if all, err := k.all(); err != nil || !bytes.Equal(all, b) {
			t.Errorf("%d bytes: all of it: %v", size, err)
		}
		read := func() (from, to int, wrong bool, err error) {
			from = random.IntN(size + 2)
			out := make([]byte, random.IntN(2*partBytes))
			n, err := k.ReadAt(out, int64(from))
			to = from + n
			if errors.Is(err, io.EOF) && from+len(out) > size {
				err = nil
			} else if err == nil && n != len(out) {
				err = io.ErrShortWrite
			}
			return from, to, from < size && !bytes.Equal(out[:n], b[from:to]), err
		}
		for range 300 {
			if from, to, wrong, err := read(); wrong || err != nil {
				t.Fatalf("%d bytes, %d to %d: %v", size, from, to, err)
			}
		}
		if size == 0 {
			continue
		}
		at := random.IntN(size)
		if _, err := f.WriteAt([]byte{b[at] ^ 1}, int64(at)); err != nil {
			t.Fatal(err)
		}
		if _, err := k.all(); err == nil {
			t.Errorf("%d bytes: read all of it with another byte at %d", size, at)
		}
		for range 300 {
			if from, to, wrong, err := read(); err == nil && (wrong || from <= at && at < to) {
				t.Fatalf("%d bytes, %d to %d, with another byte at %d: read it", size, from, to, at)
			}
		}
	}
}
