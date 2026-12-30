package pool

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"hash/crc32"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/aoyamari/warmscene/internal/pooltest"
)

// copies writes a copy of every layer to a folder and gives a reader of it.
func copies(t *testing.T, p *Pool, kind Kind, names ...string) *Copies {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		var b bytes.Buffer
		if err := p.Copy(kind, name, &b); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := &Copies{File: func(name string) (*os.File, error) { return os.Open(filepath.Join(dir, name)) }}
	t.Cleanup(func() { c.Close() })
	return c
}

// TestCopies holds points read from copies against the same points read from the pool.
func TestCopies(t *testing.T) {
	const pages = 2000
	random := rand.New(rand.NewPCG(3, 4))
	for _, kind := range []Kind{Memory, Disk} {
		m := pooltest.New(t)
		names := []string{"a", "b", "c"}
		for _, name := range names {
			var wrote []page
			for n := range uint64(pages) {
				if random.IntN(3) == 0 {
					wrote = append(wrote, full(n, byte(random.IntN(4))))
				}
			}
			if kind == Memory {
				m.Memory(name, wrote...)
			} else {
				m.Disk(name, wrote...)
			}
		}
		p := open(t, m)
		c := copies(t, p, kind, names...)
		for i := range len(names) + 1 {
			var a, b *Space
			var err, wrong error
			if kind == Memory {
				a, err = p.Memory(0, pages*PageSize, names[:i])
				b, wrong = c.Memory(0, pages*PageSize, names[:i])
			} else {
				a, err = p.Disk("root", pages*PageSize, names[:i])
				b, wrong = c.Disk("root", pages*PageSize, names[:i])
			}
			if err := errors.Join(err, wrong); err != nil {
				t.Fatal(err)
			}
			x, y := make([]byte, pages*PageSize), make([]byte, pages*PageSize)
			_, err = a.ReadAt(x, 0)
			_, wrong = b.ReadAt(y, 0)
			if err := errors.Join(err, wrong); err != nil {
				t.Fatal(err)
			}
			if sha256.Sum256(x) != sha256.Sum256(y) {
				t.Errorf("%s: %d layers read another way from their copies", kind, i)
			}
		}
	}
}

// TestCopySectors is a layer of single sectors: runs that begin and end inside a page.
func TestCopySectors(t *testing.T) {
	m := pooltest.New(t)
	const sector = 512
	data := bytes.Repeat([]byte{7}, 20*sector)
	var entries []byte
	for _, e := range [][3]uint64{{3, 9, PageSize}, {15, 2, noPlace}, {17, 11, PageSize + 9*sector}} {
		for _, x := range e {
			entries = le.AppendUint64(entries, x)
		}
	}
	m.Segment(kindLog, "x", 0, data)
	h := make([]byte, PageSize)
	le.PutUint64(h[32:], 3)
	le.PutUint32(h[40:], crc32.Checksum(entries, castagnoli))
	m.Segment(kindMap, "x", 0, append(pooltest.Seal(h, "VXMP"), entries...))
	c := copies(t, open(t, m), Disk, "x")
	s, err := c.Disk("root", 1<<20, []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 64*sector)
	if _, err := s.ReadAt(got, 0); err != nil {
		t.Fatal(err)
	}
	for i := range 64 {
		want := byte(0)
		if (i >= 3 && i < 12) || (i >= 17 && i < 28) {
			want = 7
		}
		if got[i*sector] != want || got[i*sector+sector-1] != want {
			t.Errorf("sector %d: %d", i, got[i*sector])
		}
	}
}

func TestCopyRefuses(t *testing.T) {
	m := pooltest.New(t)
	m.Memory("x", full(0, 1), full(4, 2), full(5, 0))
	p := open(t, m)
	var b bytes.Buffer
	if err := p.Copy(Memory, "x", &b); err != nil {
		t.Fatal(err)
	}
	whole := b.Bytes()
	path := filepath.Join(t.TempDir(), "copy")
	for n := range len(whole) + 1 {
		if n > 5000 && n%97 != 0 && n < len(whole)-200 {
			continue
		}
		if err := os.WriteFile(path, whole[:n], 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := readCopy(f); (err == nil) != (n == len(whole)) {
			t.Fatalf("%d of %d bytes: %v", n, len(whole), err)
		}
		f.Close()
	}
}
