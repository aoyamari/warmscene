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
)

// image is a pool file made by the test, laid out the way virtax 0.1.24 lays one out.
type image struct {
	t     *testing.T
	path  string
	file  *os.File
	place int64
}

func newImage(t *testing.T) *image {
	path := filepath.Join(t.TempDir(), "pool.img")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	return &image{t: t, path: path, file: file}
}

func seal(b []byte, magic string) []byte {
	copy(b, magic)
	le.PutUint16(b[4:], 1)
	le.PutUint32(b[PageSize-4:], crc32.Checksum(b[:PageSize-4], castagnoli))
	return b
}

func (m *image) write(b []byte, at int64) {
	m.t.Helper()
	if _, err := m.file.WriteAt(b, at); err != nil {
		m.t.Fatal(err)
	}
}

// segment writes one segment, leaving an unused one before it now and then.
func (m *image) segment(kind byte, layer string, ordinal uint32, body []byte) int64 {
	m.place += segmentSize * int64(1+ordinal%2)
	h := make([]byte, PageSize)
	h[6] = kind
	le.PutUint32(h[8:], ordinal)
	le.PutUint64(h[24:], uint64(m.place))
	le.PutUint16(h[40:], uint16(len(layer)))
	copy(h[48:], layer)
	m.write(seal(h, "VXSG"), m.place)
	m.write(body, m.place+PageSize)
	if err := m.file.Truncate(m.place + segmentSize); err != nil {
		m.t.Fatal(err)
	}
	return m.place
}

type page struct {
	number uint64
	fill   byte
}

func filled(p page) []byte { return bytes.Repeat([]byte{p.fill}, PageSize) }

func pad(b []byte) []byte { return append(b, make([]byte, (PageSize-len(b)%PageSize)%PageSize)...) }

// memory writes a layer of memory and gives where its data starts in the pool file.
func (m *image) memory(layer string, pages ...page) int64 {
	var runs, data []byte
	for _, p := range pages {
		runs = le.AppendUint64(le.AppendUint64(runs, p.number*PageSize), PageSize)
		data = append(data, filled(p)...)
	}
	for at := 0; at < len(data); at += pieceSize {
		runs = le.AppendUint32(runs, crc32.Checksum(data[at:min(at+pieceSize, len(data))], castagnoli))
	}
	h := make([]byte, PageSize)
	body := pad(bytes.Clone(runs))
	le.PutUint64(h[16:], uint64(len(pages)))
	le.PutUint64(h[24:], uint64(len(data)))
	le.PutUint64(h[32:], pieceSize)
	le.PutUint64(h[40:], uint64(PageSize+len(body)))
	le.PutUint32(h[48:], crc32.Checksum(runs, castagnoli))
	all := append(append(seal(h, "VXMM"), body...), data...)
	for i := uint32(0); len(all) > 0; i++ {
		n := min(len(all), room)
		at := m.segment(kindMemory, layer, i, all[:n])
		if all = all[n:]; len(all) == 0 && i == 0 {
			return at + 2*PageSize + int64(len(body))
		}
	}
	return 0
}

// disk writes a layer of a disk. A page filled with 0 is written as a run of zeros without data.
func (m *image) disk(layer string, pages ...page) {
	var data, entries []byte
	for _, p := range pages {
		place := noPlace
		if p.fill != 0 {
			place = uint64(PageSize + len(data))
			data = append(data, filled(p)...)
		}
		entries = le.AppendUint64(le.AppendUint64(le.AppendUint64(entries, p.number*8), 8), place)
	}
	m.segment(kindLog, layer, 0, data)
	h := make([]byte, PageSize)
	le.PutUint64(h[32:], uint64(len(pages)))
	le.PutUint32(h[40:], crc32.Checksum(entries, castagnoli))
	m.segment(kindMap, layer, 0, append(seal(h, "VXMP"), entries...))
}

func (m *image) open() *Pool {
	m.t.Helper()
	p, err := Open(m.path)
	if err != nil {
		m.t.Fatal(err)
	}
	m.t.Cleanup(func() { p.Close() })
	return p
}

func numbers(changes []Change, base uint64) []uint64 {
	var out []uint64
	for _, c := range changes {
		out = append(out, (c.At-base)/PageSize)
	}
	return out
}

func same(t *testing.T, got, want []uint64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestDiffMemory(t *testing.T) {
	m := newImage(t)
	m.memory("base", page{0, 1}, page{1, 1}, page{2, 1}, page{9, 1})
	m.memory("one", page{1, 2}, page{2, 1}, page{5, 7}, page{6, 0}) // 2 is written again with the bytes it had
	m.memory("two", page{1, 1}, page{9, 0})
	p := m.open()
	const base = 1 << 32
	at := func(layers ...string) *Space {
		s, err := p.Memory(base, 16*PageSize, layers)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	p0, p1, p2 := at("base"), at("base", "one"), at("base", "one", "two")

	changes, how, err := Diff(p0, p1)
	if err != nil {
		t.Fatal(err)
	}
	same(t, numbers(changes, base), []uint64{1, 5}) // 6 was zeros before and is zeros now
	if how.SharedLayers != 1 || how.Candidates != 4 {
		t.Errorf("%+v", how)
	}
	if changes[0].Before != sha256.Sum256(filled(page{1, 1})) || changes[0].After != sha256.Sum256(filled(page{1, 2})) {
		t.Error("the hashes are not of the pages")
	}

	changes, _, err = Diff(p1, p2)
	if err != nil {
		t.Fatal(err)
	}
	same(t, numbers(changes, base), []uint64{1, 9})
	if changes[0].Zero || !changes[1].Zero {
		t.Error("only page 9 became zeros")
	}

	changes, _, err = Diff(p0, p2) // 1 went away and came back
	if err != nil {
		t.Fatal(err)
	}
	same(t, numbers(changes, base), []uint64{5, 9})
	if changes, how, err = Diff(p1, p1); err != nil || len(changes) != 0 || how.Read != 0 {
		t.Errorf("a point against itself: %d changes, %d bytes read, %v", len(changes), how.Read, err)
	}
}

func TestDiffDisk(t *testing.T) {
	m := newImage(t)
	m.disk("base", page{0, 1}, page{3, 1}, page{400, 9})
	m.disk("one", page{3, 0}, page{400, 9}, page{401, 5})
	p := m.open()
	a, err := p.Disk("root", 1<<30, []string{"base"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.Disk("root", 1<<30, []string{"base", "one", "never written"})
	if err != nil {
		t.Fatal(err)
	}
	changes, _, err := Diff(a, b)
	if err != nil {
		t.Fatal(err)
	}
	same(t, numbers(changes, 0), []uint64{3, 401})
}

// TestAgainstPlain compares Space and Diff with the plainest thing that could work: whole arrays.
func TestAgainstPlain(t *testing.T) {
	const pages = 3000 // over a few pieces
	random := rand.New(rand.NewPCG(1, 2))
	m := newImage(t)
	now := make([]byte, pages)
	history := [][]byte{bytes.Clone(now)}
	names := []string{}
	for layer := range 6 {
		var wrote []page
		for n := range uint64(pages) {
			if random.IntN(4) == 0 || layer == 0 {
				fill := byte(random.IntN(5))
				wrote, now[n] = append(wrote, page{n, fill}), fill
			}
		}
		name := string(rune('a' + layer))
		m.memory(name, wrote...)
		names = append(names, name)
		history = append(history, bytes.Clone(now))
	}
	p := m.open()
	spaces := make([]*Space, len(history))
	for i := range history {
		var err error
		if spaces[i], err = p.Memory(0, pages*PageSize, names[:i]); err != nil {
			t.Fatal(err)
		}
		for range 200 {
			at := random.IntN(pages*PageSize - 9000)
			got := make([]byte, 1+random.IntN(9000))
			if _, err := spaces[i].ReadAt(got, int64(at)); err != nil {
				t.Fatal(err)
			}
			for j, x := range got {
				if x != history[i][(at+j)/PageSize] {
					t.Fatalf("point %d, byte %d: got %d", i, at+j, x)
				}
			}
		}
	}
	for i := range history {
		for j := range history {
			changes, _, err := Diff(spaces[i], spaces[j])
			if err != nil {
				t.Fatal(err)
			}
			var want []uint64
			for n := range history[i] {
				if history[i][n] != history[j][n] {
					want = append(want, uint64(n))
				}
			}
			same(t, numbers(changes, 0), want)
		}
	}
}

func TestLayerOverSegments(t *testing.T) {
	m := newImage(t)
	var pages []page
	for n := range uint64(17000) { // more than one segment holds
		pages = append(pages, page{n, byte(n%250) + 1})
	}
	m.memory("big", pages...)
	s, err := m.open().Memory(0, 17000*PageSize, []string{"big"})
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, PageSize)
	for _, n := range []uint64{0, 255, 256, 16300, 16381, 16382, 16383, 16384, 16999} {
		if _, err := s.ReadAt(got, int64(n*PageSize)); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, filled(pages[n])) {
			t.Errorf("page %d is another page", n)
		}
	}
}

func TestRefuses(t *testing.T) {
	flip := func(m *image, at int64) {
		b := make([]byte, 1)
		if _, err := m.file.ReadAt(b, at); err != nil {
			t.Fatal(err)
		}
		m.write([]byte{b[0] ^ 1}, at)
	}
	read := func(m *image) error {
		p, err := Open(m.path)
		if err != nil {
			return err
		}
		defer p.Close()
		s, err := p.Memory(0, 16*PageSize, []string{"x"})
		if err != nil {
			return err
		}
		_, err = s.ReadAt(make([]byte, PageSize), 0)
		return err
	}
	cases := map[string]func(*image, int64){
		"one bit of a page":        func(m *image, data int64) { flip(m, data+77) },
		"one bit of the index":     func(m *image, data int64) { flip(m, data-PageSize+3) },
		"one bit of the header":    func(m *image, data int64) { flip(m, data-2*PageSize+20) },
		"one bit of a segment":     func(m *image, data int64) { flip(m, data-3*PageSize+9) },
		"a segment that is double": func(m *image, _ int64) { m.segment(kindMemory, "x", 0, nil) },
		"a segment out of place":   func(m *image, _ int64) { m.segment(kindMemory, "x", 2, nil) },
	}
	for name, harm := range cases {
		t.Run(name, func(t *testing.T) {
			m := newImage(t)
			data := m.memory("x", page{0, 1}, page{4, 2})
			if err := read(m); err != nil {
				t.Fatal("before any harm:", err)
			}
			harm(m, data)
			if err := read(m); !errors.Is(err, ErrCorrupt) {
				t.Errorf("got %v", err)
			}
		})
	}
	m := newImage(t)
	m.memory("x", page{0, 1}, page{20, 2})
	if err := read(m); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a page past the end of the region: %v", err)
	}
	a, _ := m.open().Memory(0, 32*PageSize, []string{"x"})
	b, _ := m.open().Memory(0, 64*PageSize, []string{"x"})
	if _, _, err := Diff(a, b); err == nil {
		t.Error("compared regions of different sizes")
	}
}

func TestState(t *testing.T) {
	m := newImage(t)
	state := bytes.Repeat([]byte("state"), 3000)
	h := make([]byte, PageSize)
	le.PutUint64(h[16:], uint64(len(state)))
	le.PutUint32(h[24:], crc32.Checksum(state, castagnoli))
	at := m.segment(kindState, "point", 0, append(seal(h, "VXSV"), state...))
	p := m.open()
	got, err := p.State("point")
	if err != nil || !bytes.Equal(got, state) {
		t.Fatalf("%d bytes, %v", len(got), err)
	}
	m.write([]byte("X"), at+2*PageSize+500)
	if _, err := p.State("point"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a changed byte: %v", err)
	}
	if _, err := p.State("another"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a point that is not there: %v", err)
	}
}
