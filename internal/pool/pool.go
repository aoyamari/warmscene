// Package pool reads a virtax pool file (0.1.24) without going through virtax: it finds the segments of each
// layer, checks their checksums, and gives back the bytes. It only ever opens the pool for reading.
package pool

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"sort"
	"sync"
)

const (
	// PageSize is the unit of everything Warmscene compares: a guest page, and a block of a disk.
	PageSize = 4096

	segmentSize = 64 << 20
	pieceSize   = 1 << 20
	room        = segmentSize - PageSize // what a segment holds after its header
	noPlace     = ^uint64(0)
	workers     = 8
	maxSegments = 1 << 22 // 256 TiB of one layer, far past what a pool file holds
)

// Kinds of segment, as their headers number them.
const (
	kindLog    = 1
	kindMap    = 2
	kindMemory = 3
	kindState  = 4
)

var kinds = map[byte]Kind{kindLog: Disk, kindMap: Disk, kindMemory: Memory, kindState: State}

var (
	castagnoli = crc32.MakeTable(crc32.Castagnoli)
	le         = binary.LittleEndian
)

// ErrCorrupt is wrapped by every error that means the pool does not hold what it should.
var ErrCorrupt = errors.New("the pool does not hold what the cluster's record says")

func corrupt(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrCorrupt}, a...)...)
}

type segmentKey struct {
	kind  byte
	layer string
}

type segment struct {
	ordinal uint32
	at      int64
}

// Pool is an open pool file and the place of every segment in it.
type Pool struct {
	file     *os.File
	segments map[segmentKey][]segment
}

// Open reads the header of every segment in use.
func Open(path string) (*Pool, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	var places []int64
	for at := int64(0); at < info.Size(); at += segmentSize {
		if holdsData(file, at) {
			places = append(places, at)
		}
	}
	p, err := index(file, places, func(byte, string) error { return nil })
	if err != nil {
		file.Close()
	}
	return p, err
}

// Layer names what segments are of. A processor state has the name of its point.
type Layer struct {
	Kind Kind
	Name string
}

// OpenAt opens a pool of which only some layers are wanted, and where all of their segments are is known already. It
// reads no other header. If a place does not hold a segment of these layers, or a layer that cannot be empty has none,
// what was known is wrong or old, and the error is an ErrCorrupt.
func OpenAt(path string, places []int64, layers []Layer) (*Pool, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	wanted := map[Layer]bool{}
	for _, l := range layers {
		wanted[l] = l.Kind == Disk // nothing may ever have been written to it
	}
	p, err := index(file, places, func(kind byte, name string) error {
		l := Layer{kinds[kind], name}
		if _, ok := wanted[l]; !ok {
			return corrupt("a place in the pool does not hold what it was known to hold")
		}
		wanted[l] = true
		return nil
	})
	for l, found := range wanted {
		if err == nil && !found {
			err = corrupt("no place is known for %s layer %s", l.Kind, l.Name)
		}
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return p, nil
}

// index reads the headers at some places and tells seen what each segment is of. A place without a header was never
// used, or was given back and not yet written again: its kind is 0.
func index(file *os.File, places []int64, seen func(kind byte, name string) error) (*Pool, error) {
	p := &Pool{file: file, segments: map[segmentKey][]segment{}}
	headers := make([][]byte, len(places))
	err := each(len(places), func(i int) error {
		header := make([]byte, PageSize)
		if _, err := file.ReadAt(header, places[i]); err != nil {
			return err
		}
		headers[i] = header
		return nil
	})
	if err != nil {
		return nil, err
	}
	for i, h := range headers {
		if !sealed(h, "VXSG") || h[6] < kindLog || h[6] > kindState || int64(le.Uint64(h[24:])) != places[i] {
			if err := seen(0, ""); err != nil {
				return nil, err
			}
			continue
		}
		n := int(le.Uint16(h[40:]))
		if 48+n > PageSize-4 {
			return nil, corrupt("a segment's layer name is too long")
		}
		key := segmentKey{h[6], string(h[48 : 48+n])}
		if err := seen(key.kind, key.layer); err != nil {
			return nil, err
		}
		p.segments[key] = append(p.segments[key], segment{le.Uint32(h[8:]), places[i]})
	}
	return p, nil
}

// Close closes the pool file.
func (p *Pool) Close() error { return p.file.Close() }

// holdsData reports whether the segment at an offset was ever written: the others are holes in the file.
func holdsData(file *os.File, at int64) bool {
	const seekData = 3
	next, err := file.Seek(at, seekData)
	return err == nil && next < at+PageSize
}

// sealed checks a 4 KiB record: its magic, version 1, and the crc32c in its last four bytes.
func sealed(b []byte, magic string) bool {
	return len(b) == PageSize && string(b[:4]) == magic && le.Uint16(b[4:]) == 1 &&
		crc32.Checksum(b[:PageSize-4], castagnoli) == le.Uint32(b[PageSize-4:])
}

// gone is the place of a segment that is not in the pool.
const gone = -1

// places gives the offsets of a layer's segments in order, and refuses a duplicate. Only a log may have gaps: virtax
// takes back the segments of a log in which every byte was written again further on. Reading from a gap is refused.
func (p *Pool) places(kind byte, layer string) ([]int64, error) {
	found := append([]segment(nil), p.segments[segmentKey{kind, layer}]...)
	sort.Slice(found, func(i, j int) bool { return found[i].ordinal < found[j].ordinal })
	var out []int64
	for i, s := range found {
		if i > 0 && s.ordinal == found[i-1].ordinal {
			return nil, corrupt("layer %s has a doubled segment", layer)
		}
		if s.ordinal != uint32(len(out)) && kind != kindLog {
			return nil, corrupt("layer %s has a missing segment", layer)
		}
		if int64(s.ordinal) >= int64(maxSegments) {
			return nil, corrupt("layer %s has a segment number %d", layer, s.ordinal)
		}
		for uint32(len(out)) < s.ordinal {
			out = append(out, gone)
		}
		out = append(out, s.at)
	}
	return out, nil
}

// stream reads n bytes from the contents of segments laid end to end, each without its header.
func (p *Pool) stream(places []int64, at uint64, n int) ([]byte, error) {
	out := make([]byte, n)
	for done := 0; done < n; {
		index, within := (at+uint64(done))/room, (at+uint64(done))%room
		if index >= uint64(len(places)) {
			return nil, corrupt("a layer ends before its index says")
		}
		step := min(room-int(within), n-done)
		if _, err := p.file.ReadAt(out[done:done+step], places[index]+PageSize+int64(within)); err != nil {
			return nil, err
		}
		done += step
	}
	return out, nil
}

// State reads the VMM state of a point: processors and devices, as virtax-vmm wrote them.
func (p *Pool) State(point string) ([]byte, error) {
	places, err := p.places(kindState, point)
	if err != nil {
		return nil, err
	}
	if len(places) == 0 {
		return nil, corrupt("the point's processor state is not in the pool")
	}
	header, err := p.stream(places, 0, PageSize)
	if err != nil {
		return nil, err
	}
	if !sealed(header, "VXSV") {
		return nil, corrupt("the processor state has a header of another kind")
	}
	size := le.Uint64(header[16:])
	if size > uint64(len(places))*room {
		return nil, corrupt("the processor state is longer than its segments")
	}
	state, err := p.stream(places, PageSize, int(size))
	if err != nil {
		return nil, err
	}
	if crc32.Checksum(state, castagnoli) != le.Uint32(header[24:]) {
		return nil, corrupt("the processor state fails its checksum")
	}
	return state, nil
}

// each runs a function for 0..n-1 on a few goroutines and gives the first error.
func each(n int, do func(int) error) error {
	var (
		wait  sync.WaitGroup
		once  sync.Once
		first error
		next  = make(chan int)
		stop  = make(chan struct{})
	)
	for range min(workers, n) {
		wait.Go(func() {
			for i := range next {
				if err := do(i); err != nil {
					once.Do(func() { first = err; close(stop) })
					return
				}
			}
		})
	}
feed:
	for i := range n {
		select {
		case next <- i:
		case <-stop:
			break feed
		}
	}
	close(next)
	wait.Wait()
	return first
}
