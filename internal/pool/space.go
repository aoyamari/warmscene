package pool

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"sort"
	"sync"
)

// Space is one memory region or one disk of a point, put together from its chain of layers, lowest first. An address
// no layer wrote reads as zeros.
type Space struct {
	Name   string // of a disk
	At     uint64 // where a memory region starts in the machine's memory
	Size   uint64
	Layers []string

	layers []layer
	cache  *cache
}

// Memory opens a memory region of a point.
func (p *Pool) Memory(at, size uint64, names []string) (*Space, error) {
	return assemble(&Space{At: at, Size: size, Layers: names}, func(name string) (layer, error) { return p.memoryLayer(name) })
}

// Disk opens a disk of a point.
func (p *Pool) Disk(name string, size uint64, names []string) (*Space, error) {
	return assemble(&Space{Name: name, Size: size, Layers: names}, func(name string) (layer, error) { return p.diskLayer(name) })
}

func assemble(s *Space, open func(string) (layer, error)) (*Space, error) {
	s.cache = &cache{pieces: map[pieceKey]*loaded{}}
	s.layers = make([]layer, len(s.Layers))
	err := each(len(s.Layers), func(i int) (err error) {
		s.layers[i], err = open(s.Layers[i])
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, l := range s.layers {
		if e := l.index(); len(e) > 0 && e[len(e)-1].at+e[len(e)-1].size > s.Size {
			return nil, corrupt("a layer reaches past the end of its region or disk")
		}
	}
	return s, nil
}

// source calls do for each part of [from, to) that has bytes in some layer, the topmost layer first.
func (s *Space) source(from, to uint64, do func(from, to uint64, l int, place uint64)) {
	left := [][2]uint64{{from, to}}
	for l := len(s.layers) - 1; l >= 0 && len(left) > 0; l-- {
		var rest [][2]uint64
		for _, r := range left {
			at := r[0]
			within(s.layers[l].index(), r[0], r[1], func(x, y, place uint64) {
				if x > at {
					rest = append(rest, [2]uint64{at, x})
				}
				if place != noPlace {
					do(x, y, l, place)
				}
				at = y
			})
			if at < r[1] {
				rest = append(rest, [2]uint64{at, r[1]})
			}
		}
		left = rest
	}
}

type pieceKey struct {
	layer  layer
	number uint64
}

type loaded struct {
	once sync.Once
	data []byte
	err  error
}

// cache keeps whole pieces for ReadAt, which walks structures and comes back to the same places. It is bounded.
type cache struct {
	sync.Mutex
	pieces map[pieceKey]*loaded
}

const cachedPieces = 768

func (c *cache) get(key pieceKey) ([]byte, error) {
	c.Lock()
	entry := c.pieces[key]
	if entry == nil {
		if len(c.pieces) >= cachedPieces {
			for old := range c.pieces {
				delete(c.pieces, old)
				if len(c.pieces) < cachedPieces*3/4 {
					break
				}
			}
		}
		entry = &loaded{}
		c.pieces[key] = entry
	}
	c.Unlock()
	entry.once.Do(func() { _, entry.data, entry.err = key.layer.load(key.number, 0, pieceSize) })
	return entry.data, entry.err
}

// ReadAt reads from the region's or the disk's own offset 0. It fails past the end.
func (s *Space) ReadAt(out []byte, at int64) (int, error) {
	from, to := uint64(at), uint64(at)+uint64(len(out))
	if at < 0 || to > s.Size {
		return 0, fmt.Errorf("a read at %#x is outside the %d bytes there are", at, s.Size)
	}
	clear(out)
	var failed error
	s.source(from, to, func(x, y uint64, l int, place uint64) {
		for x < y && failed == nil {
			number, in := s.layers[l].piece(place)
			step := min(uint64(pieceSize-in), y-x)
			data, err := s.cache.get(pieceKey{s.layers[l], number})
			if err == nil && in+int(step) > len(data) {
				err = corrupt("a layer's data ends early")
			}
			if err != nil {
				failed = err
				return
			}
			copy(out[x-from:], data[in:in+int(step)])
			x, place = x+step, place+step
		}
	})
	if failed != nil {
		return 0, failed
	}
	return len(out), nil
}

// Change is one 4 KiB page or block whose bytes differ between two points.
type Change struct {
	At            uint64 // place in the machine's memory, or offset on the disk
	Before, After [sha256.Size]byte
	Zero          bool // the page or block is all zeros afterwards
}

// Compared says how much work a comparison was.
type Compared struct {
	SharedLayers int    `json:"sharedLayers"` // layers both points stand on, which need no comparison
	Candidates   int    `json:"candidates"`   // pages or blocks some layer above those wrote
	Read         uint64 `json:"read"`         // bytes read from the pool
}

// Diff gives every page or block whose bytes differ between two points. A page that was written with the bytes it
// already had is not among them: layers only say what to compare, never what changed.
func Diff(a, b *Space) ([]Change, Compared, error) {
	var how Compared
	if a.At != b.At || a.Size != b.Size || a.Name != b.Name {
		return nil, how, fmt.Errorf("the two points differ in shape")
	}
	shared := 0
	for shared < min(len(a.Layers), len(b.Layers)) && a.Layers[shared] == b.Layers[shared] {
		shared++
	}
	how.SharedLayers = shared
	numbers, err := a.wrote(shared)
	if err != nil {
		return nil, how, err
	}
	more, err := b.wrote(shared)
	if err != nil {
		return nil, how, err
	}
	numbers = append(numbers, more...)
	slices.Sort(numbers)
	numbers = slices.Compact(numbers)
	how.Candidates = len(numbers)

	const batch = 128 << 10 // 512 MiB a side at most
	var out []Change
	for start := 0; start < len(numbers); start += batch {
		part := numbers[start:min(start+batch, len(numbers))]
		left, n, err := a.pages(part)
		if err != nil {
			return nil, how, err
		}
		right, m, err := b.pages(part)
		if err != nil {
			return nil, how, err
		}
		how.Read += n + m
		found := make([]*Change, len(part))
		_ = each((len(part)+255)/256, func(group int) error {
			for i := group * 256; i < min(group*256+256, len(part)); i++ {
				x, y := left[i*PageSize:(i+1)*PageSize], right[i*PageSize:(i+1)*PageSize]
				if string(x) != string(y) {
					found[i] = &Change{At: a.At + part[i]*PageSize, Before: sha256.Sum256(x), After: sha256.Sum256(y), Zero: allZero(y)}
				}
			}
			return nil
		})
		for _, c := range found {
			if c != nil {
				out = append(out, *c)
			}
		}
	}
	return out, how, nil
}

func allZero(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}

type want struct {
	in, size, to int
}

// pages reads many pages at once, each piece of the pool only once and in the order the pool file has them.
func (s *Space) pages(numbers []uint64) ([]byte, uint64, error) {
	out := make([]byte, len(numbers)*PageSize)
	wants := map[pieceKey][]want{}
	for i, n := range numbers {
		from := n * PageSize
		s.source(from, min(from+PageSize, s.Size), func(x, y uint64, l int, place uint64) {
			for x < y {
				number, in := s.layers[l].piece(place)
				step := min(uint64(pieceSize-in), y-x)
				key := pieceKey{s.layers[l], number}
				wants[key] = append(wants[key], want{in, int(step), i*PageSize + int(x-from)})
				x, place = x+step, place+step
			}
		})
	}
	keys := make([]pieceKey, 0, len(wants))
	for k := range wants {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i].layer.physical(keys[i].number) < keys[j].layer.physical(keys[j].number)
	})
	read := make([]uint64, len(keys))
	err := each(len(keys), func(i int) error {
		list := wants[keys[i]]
		from, to := pieceSize, 0
		for _, w := range list {
			from, to = min(from, w.in), max(to, w.in+w.size)
		}
		base, data, err := keys[i].layer.load(keys[i].number, from, to)
		if err != nil {
			return err
		}
		read[i] = uint64(len(data))
		for _, w := range list {
			if w.in-base+w.size > len(data) {
				return corrupt("a layer's data ends early")
			}
			copy(out[w.to:w.to+w.size], data[w.in-base:])
		}
		return nil
	})
	var total uint64
	for _, n := range read {
		total += n
	}
	return out, total, err
}
