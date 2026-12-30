package pool

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"hash/crc32"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/aoyamari/warmscene/internal/pooltest"
)

type page = pooltest.Page

func full(number uint64, fill byte) page { return page{Number: number, Fill: fill} }

func open(t *testing.T, m *pooltest.Image) *Pool {
	t.Helper()
	p, err := Open(m.Path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	return p
}

// lookup gives the place of a segment by reading the headers.
func lookup(t *testing.T, m *pooltest.Image, kind byte, layer string, ordinal uint32) int64 {
	for _, s := range open(t, m).segments[segmentKey{kind, layer}] {
		if s.ordinal == ordinal {
			return s.at
		}
	}
	t.Fatal("no such segment")
	return 0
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
	m := pooltest.New(t)
	m.Memory("base", full(0, 1), full(1, 1), full(2, 1), full(9, 1))
	m.Memory("one", full(1, 2), full(2, 1), full(5, 7), full(6, 0)) // 2 is written again with the bytes it had
	m.Memory("two", full(1, 1), full(9, 0))
	p := open(t, m)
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
	if changes[0].Before != sha256.Sum256(pooltest.Filled(full(1, 1))) || changes[0].After != sha256.Sum256(pooltest.Filled(full(1, 2))) {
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
	m := pooltest.New(t)
	m.Disk("base", full(0, 1), full(3, 1), full(400, 9))
	m.Disk("one", full(3, 0), full(400, 9), full(401, 5))
	p := open(t, m)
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

// TestLogWithGaps is a log virtax has cleaned: segments nothing points at any more are gone, and that is no damage.
func TestLogWithGaps(t *testing.T) {
	const layer = "busy"
	build := func(places ...uint32) *pooltest.Image {
		m := pooltest.New(t)
		h, entries := make([]byte, PageSize), []byte{}
		for i, n := range places {
			m.Segment(kindLog, layer, n, pooltest.Filled(full(0, byte(n+1))))
			entries = le.AppendUint64(le.AppendUint64(le.AppendUint64(entries, uint64(i)*8), 8), uint64(n)*segmentSize+PageSize)
		}
		le.PutUint64(h[32:], uint64(len(places)))
		le.PutUint32(h[40:], crc32.Checksum(entries, castagnoli))
		m.Segment(kindMap, layer, 0, append(pooltest.Seal(h, "VXMP"), entries...))
		return m
	}
	read := func(m *pooltest.Image, at int64) (byte, error) {
		s, err := open(t, m).Disk("data", 1<<30, []string{layer})
		if err != nil {
			return 0, err
		}
		b := make([]byte, 1)
		_, err = s.ReadAt(b, at)
		return b[0], err
	}
	m := build(2, 5)
	for i, want := range []byte{3, 6} {
		if got, err := read(m, int64(i)*PageSize); err != nil || got != want {
			t.Errorf("block %d: %d, %v", i, got, err)
		}
	}
	m = build(2, 5)
	m.Write(make([]byte, PageSize), lookup(t, m, kindLog, layer, 2)) // the header of a segment that is still needed
	if _, err := read(m, 0); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a block whose segment is gone: %v", err)
	}
	m = build(2, 5)
	m.Segment(kindLog, layer, 5, nil)
	if _, err := read(m, 0); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a doubled segment: %v", err)
	}
}

// TestAgainstPlain compares Space and Diff with the plainest thing that could work: whole arrays.
func TestAgainstPlain(t *testing.T) {
	const pages = 3000 // over a few pieces
	random := rand.New(rand.NewPCG(1, 2))
	m := pooltest.New(t)
	now := make([]byte, pages)
	history := [][]byte{bytes.Clone(now)}
	names := []string{}
	for layer := range 6 {
		var wrote []page
		for n := range uint64(pages) {
			if random.IntN(4) == 0 || layer == 0 {
				fill := byte(random.IntN(5))
				wrote, now[n] = append(wrote, full(n, fill)), fill
			}
		}
		name := string(rune('a' + layer))
		m.Memory(name, wrote...)
		names = append(names, name)
		history = append(history, bytes.Clone(now))
	}
	p := open(t, m)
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
	m := pooltest.New(t)
	var pages []page
	for n := range uint64(17000) { // more than one segment holds
		pages = append(pages, full(n, byte(n%250)+1))
	}
	m.Memory("big", pages...)
	s, err := open(t, m).Memory(0, 17000*PageSize, []string{"big"})
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, PageSize)
	for _, n := range []uint64{0, 255, 256, 16300, 16381, 16382, 16383, 16384, 16999} {
		if _, err := s.ReadAt(got, int64(n*PageSize)); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, pooltest.Filled(pages[n])) {
			t.Errorf("page %d is another page", n)
		}
	}
}

func TestRefuses(t *testing.T) {
	flip := func(m *pooltest.Image, at int64) {
		b := make([]byte, 1)
		if _, err := m.File.ReadAt(b, at); err != nil {
			t.Fatal(err)
		}
		m.Write([]byte{b[0] ^ 1}, at)
	}
	read := func(m *pooltest.Image) error {
		p, err := Open(m.Path)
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
	cases := map[string]func(*pooltest.Image, int64){
		"one bit of a page":        func(m *pooltest.Image, data int64) { flip(m, data+77) },
		"one bit of the index":     func(m *pooltest.Image, data int64) { flip(m, data-PageSize+3) },
		"one bit of the header":    func(m *pooltest.Image, data int64) { flip(m, data-2*PageSize+20) },
		"one bit of a segment":     func(m *pooltest.Image, data int64) { flip(m, data-3*PageSize+9) },
		"a segment that is double": func(m *pooltest.Image, _ int64) { m.Segment(kindMemory, "x", 0, nil) },
		"a segment out of place":   func(m *pooltest.Image, _ int64) { m.Segment(kindMemory, "x", 2, nil) },
	}
	for name, harm := range cases {
		t.Run(name, func(t *testing.T) {
			m := pooltest.New(t)
			data := m.Memory("x", full(0, 1), full(4, 2))
			if err := read(m); err != nil {
				t.Fatal("before any harm:", err)
			}
			harm(m, data)
			if err := read(m); !errors.Is(err, ErrCorrupt) {
				t.Errorf("got %v", err)
			}
		})
	}
	short := pooltest.New(t)
	header := make([]byte, PageSize)
	at := short.Memory("x", full(0, 1)) - 2*PageSize
	if _, err := short.File.ReadAt(header, at); err != nil {
		t.Fatal(err)
	}
	le.PutUint64(header[40:], room) // as if the segment with the data were missing
	short.Write(pooltest.Seal(header, "VXMM"), at)
	if _, err := open(t, short).Memory(0, 16*PageSize, []string{"x"}); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a layer without its last segment: %v", err)
	}

	m := pooltest.New(t)
	m.Memory("x", full(0, 1), full(20, 2))
	if err := read(m); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a page past the end of the region: %v", err)
	}
	a, _ := open(t, m).Memory(0, 32*PageSize, []string{"x"})
	b, _ := open(t, m).Memory(0, 64*PageSize, []string{"x"})
	if _, _, err := Diff(a, b); err == nil {
		t.Error("compared regions of different sizes")
	}
}

func TestState(t *testing.T) {
	m := pooltest.New(t)
	state := bytes.Repeat([]byte("state"), 3000)
	at := m.State("point", state)
	p := open(t, m)
	got, err := p.State("point")
	if err != nil || !bytes.Equal(got, state) {
		t.Fatalf("%d bytes, %v", len(got), err)
	}
	m.Write([]byte("X"), at+2*PageSize+500)
	if _, err := p.State("point"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a changed byte: %v", err)
	}
	if _, err := p.State("another"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a point that is not there: %v", err)
	}
}

func TestOpenAt(t *testing.T) {
	m := pooltest.New(t)
	m.Memory("base", full(0, 1), full(3, 2))
	m.Memory("other", full(0, 9))
	m.Disk("root", full(0, 1))
	places := []int64{lookup(t, m, kindMemory, "base", 0), lookup(t, m, kindLog, "root", 0), lookup(t, m, kindMap, "root", 0)}
	layers := []Layer{{Memory, "base"}, {Disk, "root"}, {Disk, "never written"}}

	p, err := OpenAt(m.Path, places, layers)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if len(p.segments) != 3 {
		t.Errorf("%d layers", len(p.segments))
	}
	if _, err := p.Memory(0, 16*PageSize, []string{"base"}); err != nil {
		t.Error(err)
	}
	if _, err := p.Memory(0, 16*PageSize, []string{"other"}); !errors.Is(err, ErrCorrupt) {
		t.Error("read a layer that was not asked for:", err)
	}
	for name, x := range map[string]struct {
		places []int64
		layers []Layer
	}{
		"a place of another layer":  {append(slices.Clone(places), lookup(t, m, kindMemory, "other", 0)), layers},
		"a place that is not used":  {append(slices.Clone(places), 0), layers},
		"memory without a place":    {places[1:], layers},
		"a point without its state": {places, append(slices.Clone(layers), Layer{State, "point"})},
		"the same name, not memory": {places, []Layer{{Disk, "base"}, {Disk, "root"}}},
	} {
		if _, err := OpenAt(m.Path, x.places, x.layers); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
