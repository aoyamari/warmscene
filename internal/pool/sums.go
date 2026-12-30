package pool

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
)

// Sums has the SHA-256 of every 4 KiB page of a memory region or a disk that is not all zeros.
type Sums struct {
	layers []string
	pages  map[uint64][sha256.Size]byte
}

// Sums reads the pages of a region or a disk. Given the sums of an older point that this one stands on, it reads only
// the pages written since, and the older sums are used up.
func (s *Space) Sums(older *Sums) (*Sums, error) {
	out := &Sums{layers: s.Layers, pages: map[uint64][sha256.Size]byte{}}
	from := 0
	if older != nil && len(older.layers) <= len(s.Layers) && slices.Equal(older.layers, s.Layers[:len(older.layers)]) {
		out.pages, from = older.pages, len(older.layers)
	}
	numbers, err := s.wrote(from)
	if err != nil {
		return nil, err
	}
	const batch = 64 << 10 // 256 MiB
	for start := 0; start < len(numbers); start += batch {
		part := numbers[start:min(start+batch, len(numbers))]
		b, _, err := s.pages(part)
		if err != nil {
			return nil, err
		}
		sums, zero := make([][sha256.Size]byte, len(part)), make([]bool, len(part))
		_ = each((len(part)+255)/256, func(group int) error {
			for i := group * 256; i < min(group*256+256, len(part)); i++ {
				x := b[i*PageSize : (i+1)*PageSize]
				sums[i], zero[i] = sha256.Sum256(x), allZero(x)
			}
			return nil
		})
		for i, n := range part {
			if zero[i] {
				delete(out.pages, n)
			} else {
				out.pages[n] = sums[i]
			}
		}
	}
	return out, nil
}

// Content is one hash of everything a region or a disk holds: the SHA-256 of the number and the SHA-256 of every page
// that is not all zeros, in order. The number has 8 bytes, little-endian.
func (s *Sums) Content() string {
	numbers := make([]uint64, 0, len(s.pages))
	for n := range s.pages {
		numbers = append(numbers, n)
	}
	slices.Sort(numbers)
	h := sha256.New()
	for _, n := range numbers {
		sum := s.pages[n]
		h.Write(append(le.AppendUint64(nil, n), sum[:]...))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// mostPages is how many pages are looked at in one go: 512 GiB of them. A run of zeros can be of any length and needs no
// bytes in the pool, so a damaged one could ask for more numbers than there is memory.
const mostPages = 1 << 27

// wrote gives the numbers of the pages that the layers from one on wrote, in order.
func (s *Space) wrote(from int) ([]uint64, error) {
	var numbers []uint64
	left := uint64(mostPages)
	for _, l := range s.layers[from:] {
		for _, e := range l.index() {
			if e.size == 0 {
				continue
			}
			first, last := e.at/PageSize, (e.at+e.size-1)/PageSize
			if last-first >= left {
				return nil, fmt.Errorf("the layers wrote more than %d GiB, which is more than this program looks at", mostPages*PageSize>>30)
			}
			left -= last - first + 1
			for n := first; n <= last; n++ {
				numbers = append(numbers, n)
			}
		}
	}
	slices.Sort(numbers)
	return slices.Compact(numbers), nil
}
