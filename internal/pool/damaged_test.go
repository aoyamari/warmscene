package pool

import (
	"errors"
	"hash/crc32"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aoyamari/warmscene/internal/pooltest"
)

// The checksums of the layers below are right. What they say is not possible, as if a pool had been made to be read by
// this program, or a bug had written it.

func words(x ...uint64) []byte {
	var out []byte
	for _, n := range x {
		out = le.AppendUint64(out, n)
	}
	return out
}

// diskMap writes a disk's map that says it has count entries.
func diskMap(m *pooltest.Image, layer string, count uint64, entries []byte) {
	h := make([]byte, PageSize)
	le.PutUint64(h[32:], count)
	sum := entries
	if n := count * 24; n < uint64(len(entries)) { // what a reader reads that multiplies first
		sum = entries[:n]
	}
	le.PutUint32(h[40:], crc32.Checksum(sum, castagnoli))
	m.Segment(kindMap, layer, 0, append(pooltest.Seal(h, "VXMP"), entries...))
}

// memoryIndex writes the index of a layer of memory, with its data after it.
func memoryIndex(m *pooltest.Image, layer string, runs, size, data uint64, index, content []byte) {
	h := make([]byte, PageSize)
	for i, x := range []uint64{runs, size, pieceSize, data} {
		le.PutUint64(h[16+i*8:], x)
	}
	le.PutUint32(h[48:], crc32.Checksum(index, castagnoli))
	body := append(index, make([]byte, (PageSize-len(index)%PageSize)%PageSize)...)
	m.Segment(kindMemory, layer, 0, append(append(pooltest.Seal(h, "VXMM"), body...), content...))
}

// whole reads everything a space has, the ways a comparison and a walk read it.
func whole(s *Space) error {
	if _, err := s.Sums(nil); err != nil {
		return err
	}
	_, err := s.ReadAt(make([]byte, min(s.Size, 1<<20)), 0)
	return err
}

func TestDamagedDisk(t *testing.T) {
	const max = math.MaxUint64
	for name, x := range map[string]struct {
		count   uint64
		entries []byte
	}{
		"so many entries that their size is 0":  {1 << 61, words(0, 8, noPlace)},
		"so many entries that their size is 24": {1<<61 + 1, words(0, 8, noPlace)},
		"more entries than the segment holds":   {room/24 + 1, words(0, 8, noPlace)},
		"a run at a sector past any disk":       {1, words(1<<55, 8, noPlace)},
		"a run of more sectors than any disk":   {1, words(0, 1<<55+8, noPlace)},
		"a run that ends before it begins":      {1, words(1<<55-8, 16, noPlace)},
		"a run whose bytes have no end":         {1, words(0, 16, max-PageSize)},
		"a run no disk is long enough for":      {1, words(8, 1<<54, noPlace)},
		"a run over the one before it":          {2, words(0, 16, noPlace, 8, 8, noPlace)},
	} {
		t.Run(name, func(t *testing.T) {
			m := pooltest.New(t)
			m.Segment(kindLog, "x", 0, make([]byte, PageSize))
			diskMap(m, "x", x.count, x.entries)
			s, err := open(t, m).Disk("root", 1<<30, []string{"x"})
			if err == nil {
				err = whole(s)
			}
			if !errors.Is(err, ErrCorrupt) {
				t.Errorf("got %v", err)
			}
		})
	}
}

func TestDamagedMemory(t *testing.T) {
	const max = math.MaxUint64
	content := make([]byte, PageSize)
	sum := le.AppendUint32(nil, crc32.Checksum(content, castagnoli))
	for name, x := range map[string]struct {
		runs, size, data uint64
		index            []byte
	}{
		"runs that are too long and add up again": {2, 2 * PageSize, 2 * PageSize, words(PageSize, max-PageSize+1, 2*PageSize, 3*PageSize)},
		"a run that ends before it begins":        {1, PageSize, 2 * PageSize, words(max-PageSize+1, PageSize)},
		"more runs than pages":                    {1 << 60, PageSize, 2 * PageSize, words(0, PageSize)},
		"more data than segments":                 {1, max - PageSize + 1, 2 * PageSize, words(0, max-PageSize+1)},
		"data past the last segment":              {1, PageSize, max - PageSize + 1, words(0, PageSize)},
	} {
		t.Run(name, func(t *testing.T) {
			m := pooltest.New(t)
			memoryIndex(m, "x", x.runs, x.size, x.data, append(x.index, sum...), content)
			s, err := open(t, m).Memory(0, 1<<30, []string{"x"})
			if err == nil {
				err = whole(s)
			}
			if !errors.Is(err, ErrCorrupt) {
				t.Errorf("got %v", err)
			}
		})
	}
	m := pooltest.New(t)
	memoryIndex(m, "x", 1, PageSize, 2*PageSize, append(words(0, PageSize), sum...), content)
	if s, err := open(t, m).Memory(0, 1<<30, []string{"x"}); err != nil || whole(s) != nil {
		t.Errorf("one that is not damaged: %v", err)
	}
}

func asCopy(t *testing.T, b []byte) *Copies {
	t.Helper()
	path := filepath.Join(t.TempDir(), "copy")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Copies{File: func(string) (*os.File, error) { return os.Open(path) }}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestDamagedCopy(t *testing.T) {
	page := make([]byte, PageSize)
	made := func(runs ...uint64) []byte {
		b := append(append([]byte{}, page...), words(runs...)...)
		return append(append(b, words(uint64(len(runs)/3), PageSize)...), copyMagic...)
	}
	for name, b := range map[string][]byte{
		"a run that ends before it begins": made(math.MaxUint64-PageSize+1, 2*PageSize, noPlace, 0, PageSize, 0),
		"the same bytes in two runs":       made(0, PageSize, 0, PageSize, PageSize, 0),
		"bytes in no run":                  made(0, PageSize/2, 0),
	} {
		s, err := asCopy(t, b).Disk("root", 1<<30, []string{"x"})
		if err == nil {
			err = whole(s)
		}
		if !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
	s, err := asCopy(t, made(0, PageSize, 0)).Disk("root", 1<<30, []string{"x"})
	if err != nil || whole(s) != nil {
		t.Errorf("one that is not damaged: %v", err)
	}
	// A run of zeros needs no bytes, so nothing but a limit keeps a long one from asking for all the memory there is.
	s, err = asCopy(t, made(0, PageSize, 0, 1<<30, 1<<59, noPlace)).Disk("root", 1<<60, []string{"x"})
	if err == nil {
		err = whole(s)
	}
	if err == nil || !strings.Contains(err.Error(), "more than this program looks at") {
		t.Errorf("a run of zeros without an end: %v", err)
	}
}

// Every byte before the table is in exactly one run. Where a page is there twice, the lengths still add up to all the
// bytes there are, so nothing but a look at the places can tell.
func TestCopyUsesEveryByteOnce(t *testing.T) {
	const size, none = PageSize, noPlace
	for name, c := range map[string]struct {
		pages int
		runs  []byte
		want  string // of the error, or nothing if there is none
	}{
		"in the order of the addresses":      {2, words(0, size, 0, size, size, size), ""},
		"in another order":                   {2, words(0, size, size, size, size, 0), ""},
		"with zeros in between":              {2, words(0, size, 0, size, size, none, 2*size, size, size), ""},
		"with runs that end inside a page":   {2, words(0, 512, size, 512, size, 0, 2*size, size-512, size+512), ""},
		"nothing at all":                     {0, nil, ""},
		"nothing but zeros":                  {0, words(0, size, none), ""},
		"the first page twice":               {2, words(0, size, 0, size, size, 0), "in two runs"},
		"the last page twice":                {2, words(0, size, size, size, size, size), "in no run"},
		"half a page twice and half never":   {2, words(0, size, 0, size, size, size/2), "in two runs"},
		"a run inside another":               {2, words(0, size+size/2, 0, 2*size, size/2, size/2), "in two runs"},
		"an empty run":                       {2, words(0, 2*size, 0, 2*size, 0, 0), "an empty run"},
		"an empty run of zeros":              {2, words(0, 2*size, 0, 2*size, 0, none), "an empty run"},
		"a page that is in no run":           {2, words(0, size, 0), "in no run"},
		"a page that is in no run, at first": {2, words(0, size, size), "in no run"},
	} {
		var b []byte
		for n := range c.pages {
			b = append(b, pooltest.Filled(full(uint64(n), byte(n+1)))...)
		}
		b = append(append(append(b, c.runs...), words(uint64(len(c.runs)/runBytes), uint64(c.pages)*size)...), copyMagic...)
		s, err := asCopy(t, b).Disk("root", 4*size, []string{"x"})
		if err == nil {
			err = whole(s)
		}
		if c.want == "" && err != nil || c.want != "" && (!errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// An empty entry in a map of the pool is of no bytes, and a copy of the layer has no run for it.
func TestCopyLeavesOutEmptyRuns(t *testing.T) {
	m := pooltest.New(t)
	m.Segment(kindLog, "x", 0, pooltest.Filled(full(0, 7)))
	diskMap(m, "x", 3, words(0, 0, noPlace, 0, 8, PageSize, 8, 0, 2*PageSize))
	s, err := copies(t, open(t, m), Disk, "x").Disk("root", 1<<20, []string{"x"})
	if err != nil || len(s.layers[0].index()) != 1 || whole(s) != nil {
		t.Errorf("%v", err)
	}
}

// FuzzLayer reads layers that say anything at all, with checksums that are right.
func FuzzLayer(f *testing.F) {
	f.Add(byte(kindMap), uint64(1), uint64(0), uint64(0), words(0, 8, PageSize))
	f.Add(byte(kindMap), uint64(1<<61), uint64(0), uint64(0), words(0, 8, PageSize))
	f.Add(byte(kindMemory), uint64(1), uint64(PageSize), uint64(2*PageSize), append(words(0, PageSize), 0, 0, 0, 0))
	f.Add(byte(kindMemory), uint64(2), uint64(PageSize), uint64(2*PageSize), append(words(0, 1<<63, 1<<63, 1<<63+PageSize), 0, 0, 0, 0))
	f.Fuzz(func(t *testing.T, kind byte, count, size, data uint64, body []byte) {
		if len(body) > 1<<16 {
			return
		}
		m := pooltest.New(t)
		var s *Space
		var err error
		if kind == kindMap {
			m.Segment(kindLog, "x", 0, make([]byte, PageSize))
			diskMap(m, "x", count, body)
			s, err = open(t, m).Disk("root", 1<<22, []string{"x"})
		} else {
			memoryIndex(m, "x", count, size, data, body, nil)
			s, err = open(t, m).Memory(0, 1<<22, []string{"x"})
		}
		if err == nil {
			_ = whole(s)
		}
	})
}

// FuzzCopy reads copies of layers that hold anything at all.
func FuzzCopy(f *testing.F) {
	m := make([]byte, PageSize)
	f.Add(append(append(m, words(0, PageSize, 0, 1, PageSize)...), copyMagic...))
	f.Add(append(words(0, 1<<63, noPlace, 1<<63, 1<<63, noPlace, 2, 0), copyMagic...))
	f.Fuzz(func(t *testing.T, b []byte) {
		if s, err := asCopy(t, b).Disk("root", 1<<22, []string{"x"}); err == nil {
			_ = whole(s)
		}
	})
}
