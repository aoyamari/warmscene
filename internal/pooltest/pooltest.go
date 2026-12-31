// Package pooltest makes small pool files for tests, laid out the way virtax 0.1.24 lays one out. It shares nothing with
// the package that reads them.
package pooltest

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"
)

// PageSize is the size of a page and of every header.
const PageSize = 4096

// Kinds of segment.
const (
	KindLog    = 1
	KindMap    = 2
	KindMemory = 3
	KindState  = 4
)

const (
	segmentSize = 64 << 20
	pieceSize   = 1 << 20
	room        = segmentSize - PageSize
	noPlace     = ^uint64(0)
)

var (
	castagnoli = crc32.MakeTable(crc32.Castagnoli)
	le         = binary.LittleEndian
)

// Image is a pool file made by the test, laid out the way virtax 0.1.24 lays one out.
type Image struct {
	t     testing.TB
	Path  string
	File  *os.File
	place int64
}

// New makes an empty pool file.
func New(t testing.TB) *Image {
	path := filepath.Join(t.TempDir(), "pool.img")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	return &Image{t: t, Path: path, File: file}
}

// Seal gives a 4 KiB record its magic, its version and its checksum.
func Seal(b []byte, magic string) []byte {
	copy(b, magic)
	le.PutUint16(b[4:], 1)
	le.PutUint32(b[PageSize-4:], crc32.Checksum(b[:PageSize-4], castagnoli))
	return b
}

// Write puts bytes anywhere in the file.
func (m *Image) Write(b []byte, at int64) {
	m.t.Helper()
	if _, err := m.File.WriteAt(b, at); err != nil {
		m.t.Fatal(err)
	}
}

// Segment writes one segment, leaving an unused one before it now and then.
func (m *Image) Segment(kind byte, layer string, ordinal uint32, body []byte) int64 {
	m.place += segmentSize * int64(1+ordinal%2)
	h := make([]byte, PageSize)
	h[6] = kind
	le.PutUint32(h[8:], ordinal)
	le.PutUint64(h[24:], uint64(m.place))
	le.PutUint16(h[40:], uint16(len(layer)))
	copy(h[48:], layer)
	m.Write(Seal(h, "VXSG"), m.place)
	m.Write(body, m.place+PageSize)
	if err := m.File.Truncate(m.place + segmentSize); err != nil {
		m.t.Fatal(err)
	}
	return m.place
}

// Page is a page of a layer, filled with one byte.
type Page struct {
	Number uint64
	Fill   byte
}

// Filled gives the bytes of a page.
func Filled(p Page) []byte { return bytes.Repeat([]byte{p.Fill}, PageSize) }

func pad(b []byte) []byte { return append(b, make([]byte, (PageSize-len(b)%PageSize)%PageSize)...) }

// Memory writes a layer of memory and gives where its data starts in the pool file.
func (m *Image) Memory(layer string, pages ...Page) int64 {
	var runs, data []byte
	for _, p := range pages {
		runs = le.AppendUint64(le.AppendUint64(runs, p.Number*PageSize), PageSize)
		data = append(data, Filled(p)...)
	}
	return m.memory(layer, runs, data)
}

// Whole writes a layer of memory that has every page from the first on, whatever is in them.
func (m *Image) Whole(layer string, data []byte) {
	var runs []byte
	for at := range len(data) / PageSize {
		runs = le.AppendUint64(le.AppendUint64(runs, uint64(at)*PageSize), PageSize)
	}
	m.memory(layer, runs, data)
}

func (m *Image) memory(layer string, runs, data []byte) int64 {
	number := len(runs) / 16
	for at := 0; at < len(data); at += pieceSize {
		runs = le.AppendUint32(runs, crc32.Checksum(data[at:min(at+pieceSize, len(data))], castagnoli))
	}
	h := make([]byte, PageSize)
	body := pad(bytes.Clone(runs))
	le.PutUint64(h[16:], uint64(number))
	le.PutUint64(h[24:], uint64(len(data)))
	le.PutUint64(h[32:], pieceSize)
	le.PutUint64(h[40:], uint64(PageSize+len(body)))
	le.PutUint32(h[48:], crc32.Checksum(runs, castagnoli))
	all := append(append(Seal(h, "VXMM"), body...), data...)
	for i := uint32(0); len(all) > 0; i++ {
		n := min(len(all), room)
		at := m.Segment(KindMemory, layer, i, all[:n])
		if all = all[n:]; len(all) == 0 && i == 0 {
			return at + 2*PageSize + int64(len(body))
		}
	}
	return 0
}

// Disk writes a layer of a disk. A page filled with 0 is written as a run of zeros without data.
func (m *Image) Disk(layer string, pages ...Page) {
	var data, entries []byte
	for _, p := range pages {
		place := noPlace
		if p.Fill != 0 {
			place = uint64(PageSize + len(data))
			data = append(data, Filled(p)...)
		}
		entries = le.AppendUint64(le.AppendUint64(le.AppendUint64(entries, p.Number*8), 8), place)
	}
	m.Segment(KindLog, layer, 0, data)
	h := make([]byte, PageSize)
	le.PutUint64(h[32:], uint64(len(pages)))
	le.PutUint32(h[40:], crc32.Checksum(entries, castagnoli))
	m.Segment(KindMap, layer, 0, append(Seal(h, "VXMP"), entries...))
}

// State writes the processor state of a point and gives where its segment starts.
func (m *Image) State(point string, state []byte) int64 {
	h := make([]byte, PageSize)
	le.PutUint64(h[16:], uint64(len(state)))
	le.PutUint32(h[24:], crc32.Checksum(state, castagnoli))
	return m.Segment(KindState, point, 0, append(Seal(h, "VXSV"), state...))
}
