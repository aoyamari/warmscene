package pool

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
)

// A copy of a layer is one file, so that a point can be read where there is no pool:
//
//	the bytes the layer wrote, run after run
//	a table of n runs, 24 bytes each: where the run is in the memory region or on the disk, how long it is, and where
//	its bytes are in this file, or 2^64-1 for a run of zeros
//	24 bytes: n, where the table starts in this file, and "WSLAYER1"
//
// All numbers are little-endian and have 8 bytes. The runs are in the order of their addresses and never overlap, and
// none is empty. Their bytes can be in any other order, but every byte before the table is in exactly one run.
const (
	copyMagic = "WSLAYER1"
	runBytes  = 24
)

// Kind says whether a layer is of a machine's memory or of a disk.
type Kind string

// The kinds of layer. A point's processor state is kept like one.
const (
	Memory Kind = "memory"
	Disk   Kind = "disk"
	State  Kind = "state"
)

func (p *Pool) layer(kind Kind, name string) (layer, error) {
	if kind == Memory {
		return p.memoryLayer(name)
	}
	return p.diskLayer(name)
}

// Copy writes a copy of a layer. Pages of zeros are left out of the bytes and noted as runs of zeros.
func (p *Pool) Copy(kind Kind, name string, to io.Writer) error {
	l, err := p.layer(kind, name)
	if err != nil {
		return err
	}
	// The order the pool has the bytes in is the quickest to read, and becomes the order of the copy.
	from := slices.Clone(l.index())
	var parts []extent
	for _, e := range from {
		for e.size > 0 { // no part crosses a piece, so each is read at once
			step := e.size
			if e.place != noPlace {
				step = min(step, pieceSize-e.place%pieceSize)
			}
			parts = append(parts, extent{e.at, step, e.place})
			e.at, e.size = e.at+step, e.size-step
			if e.place != noPlace {
				e.place += step
			}
		}
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].place < parts[j].place })

	var (
		runs  []extent
		wrote uint64
	)
	add := func(x extent) {
		if n := len(runs); n > 0 {
			last := &runs[n-1]
			if last.at+last.size == x.at && (last.place == noPlace) == (x.place == noPlace) && (x.place == noPlace || last.place+last.size == x.place) {
				last.size += x.size
				return
			}
		}
		runs = append(runs, x)
	}
	const batch = 64
	for start := 0; start < len(parts); start += batch {
		group := parts[start:min(start+batch, len(parts))]
		data := make([][]byte, len(group))
		if err := each(len(group), func(i int) error {
			if group[i].place == noPlace {
				return nil
			}
			number, in := l.piece(group[i].place)
			base, b, err := l.load(number, in, in+int(group[i].size))
			if err != nil {
				return err
			}
			if in-base+int(group[i].size) > len(b) {
				return corrupt("layer %s ends early", name)
			}
			data[i] = b[in-base : in-base+int(group[i].size)]
			return nil
		}); err != nil {
			return err
		}
		for i, g := range group {
			if g.place == noPlace {
				add(g)
				continue
			}
			b := data[i]
			for at := uint64(0); at < g.size; {
				// A whole page if one starts here, or else what is left of the page this is in.
				step := min(PageSize-(g.at+at)%PageSize, g.size-at)
				piece := b[at : at+step]
				if step == PageSize && allZero(piece) {
					add(extent{g.at + at, step, noPlace})
				} else {
					if _, err := to.Write(piece); err != nil {
						return err
					}
					add(extent{g.at + at, step, wrote})
					wrote += step
				}
				at += step
			}
		}
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].at < runs[j].at })
	end := make([]byte, 0, len(runs)*runBytes+runBytes)
	for _, r := range runs {
		end = binary.LittleEndian.AppendUint64(end, r.at)
		end = binary.LittleEndian.AppendUint64(end, r.size)
		end = binary.LittleEndian.AppendUint64(end, r.place)
	}
	end = binary.LittleEndian.AppendUint64(end, uint64(len(runs)))
	end = binary.LittleEndian.AppendUint64(end, wrote)
	_, err = to.Write(append(end, copyMagic...))
	return err
}

// copied is a layer read back from its copy.
type copied struct {
	extents
	file *os.File
	size uint64 // of the bytes
}

// readCopy reads the table of a copy. The file stays the caller's to close if it is not one.
func readCopy(f *os.File) (*copied, error) {
	bad := func(what string) (*copied, error) { return nil, corrupt("%s: %s", filepath.Base(f.Name()), what) }
	l := &copied{file: f}
	end := make([]byte, runBytes)
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() < runBytes {
		return bad("it is not a copy of a layer")
	}
	if _, err := f.ReadAt(end, info.Size()-runBytes); err != nil || string(end[16:]) != copyMagic {
		return bad("it is not a copy of a layer")
	}
	n, table := le.Uint64(end), le.Uint64(end[8:])
	if n > uint64(info.Size())/runBytes || table > uint64(info.Size()) || table+n*runBytes+runBytes != uint64(info.Size()) {
		return bad("its table is cut short")
	}
	b := make([]byte, n*runBytes)
	if _, err := f.ReadAt(b, int64(table)); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	l.size = table
	var kept []extent // the runs that have bytes here
	for i := range n {
		e := extent{le.Uint64(b[i*runBytes:]), le.Uint64(b[i*runBytes+8:]), le.Uint64(b[i*runBytes+16:])}
		if e.size == 0 {
			return bad("it has an empty run")
		}
		if e.place != noPlace {
			if e.place > table || e.size > table-e.place {
				return bad("a run reaches past its bytes")
			}
			kept = append(kept, e)
		}
		l.extents = append(l.extents, e)
	}
	// Lengths that add up do not show that each byte is used once: two runs can be of the same bytes, and others of none.
	sort.Slice(kept, func(i, j int) bool { return kept[i].place < kept[j].place })
	var next uint64
	for _, e := range kept {
		if e.place < next {
			return bad("it has bytes that are in two runs")
		}
		if e.place > next {
			return bad("it has bytes that are in no run")
		}
		next += e.size
	}
	if next != table {
		return bad("it has bytes that are in no run")
	}
	if err := l.check(); err != nil {
		return bad("its runs are out of order")
	}
	return l, nil
}

func (l *copied) piece(place uint64) (uint64, int) {
	return place / pieceSize, int(place % pieceSize)
}

func (l *copied) physical(number uint64) int64 { return int64(number * pieceSize) }

func (l *copied) load(number uint64, from, to int) (int, []byte, error) {
	at := number * pieceSize
	to = int(min(uint64(to), l.size-at))
	b := make([]byte, to-from)
	_, err := l.file.ReadAt(b, int64(at)+int64(from))
	return from, b, err
}

// Copies puts memory regions and disks together from copies of their layers. File opens a layer's copy.
type Copies struct {
	File func(layer string) (*os.File, error)

	lock sync.Mutex
	open map[string]*copied
}

func (c *Copies) layer(name string) (layer, error) {
	c.lock.Lock()
	defer c.lock.Unlock()
	if l := c.open[name]; l != nil {
		return l, nil
	}
	f, err := c.File(name)
	if err != nil {
		return nil, err
	}
	l, err := readCopy(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	if c.open == nil {
		c.open = map[string]*copied{}
	}
	c.open[name] = l
	return l, nil
}

// Memory opens a memory region of a point.
func (c *Copies) Memory(at, size uint64, names []string) (*Space, error) {
	return assemble(&Space{At: at, Size: size, Layers: names}, c.layer)
}

// Disk opens a disk of a point.
func (c *Copies) Disk(name string, size uint64, names []string) (*Space, error) {
	return assemble(&Space{Name: name, Size: size, Layers: names}, c.layer)
}

// Close closes the copies that were opened.
func (c *Copies) Close() error {
	var errs []error
	for _, l := range c.open {
		errs = append(errs, l.file.Close())
	}
	c.open = nil
	return errors.Join(errs...)
}

// Holds gives how many bytes a layer wrote, runs of zeros not counted: no copy of it is much larger.
func (p *Pool) Holds(kind Kind, name string) (uint64, error) {
	l, err := p.layer(kind, name)
	if err != nil {
		return 0, err
	}
	var n uint64
	for _, e := range l.index() {
		if e.place != noPlace {
			n += e.size
		}
	}
	return n, nil
}
