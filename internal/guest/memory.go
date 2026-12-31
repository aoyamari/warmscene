// Package guest reads a Linux guest from the outside. From the memory and the processor state a point holds, it finds
// the guest kernel, walks its process list and page tables, and says what each page of physical memory was at the
// moment of the capture. Nothing runs in the guest, and the guest is told nothing.
package guest

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

var le = binary.LittleEndian

// ErrUnknown means the guest is not one this package knows for certain. It never guesses at a kernel's structures.
var ErrUnknown = errors.New("the guest's kernel is not one this program knows")

// ErrDamaged means that what the point keeps besides its bytes, the state of its processors and the list of its memory
// regions, is of a kind this package knows, and is not whole or cannot be. It says nothing about which kernel it is.
var ErrDamaged = errors.New("the point is damaged")

// ErrIncomplete means the point does not hold all the memory its machine had. That is damage, and says nothing about
// which kernel it is.
var ErrIncomplete = errors.New("the point does not hold all of its machine's memory")

const (
	pageSize = 4096
	present  = 1 << 0
	writable = 1 << 1
	user     = 1 << 2
	large    = 1 << 7
	noExec   = 1 << 63
	address  = 0x000FFFFFFFFFF000
)

// Region is a part of the machine's memory as a point keeps it: one byte after another from 0 to the size of the memory.
// The guest sees the same bytes at other addresses, with a hole below 4 GiB.
type Region struct {
	At, Size uint64
	io.ReaderAt
}

// memory reads physical and virtual addresses. The first failure to read sticks, and every later read gives zeros:
// a walk checks it once, at its end.
type memory struct {
	regions   []Region
	stretches []stretch
	pages     map[uint64][]byte
	root      uint64 // physical address of the top page table
	failed    error
}

// stretch is a run of guest physical addresses and the place in the machine's memory its bytes are kept at.
type stretch struct{ at, size, kept uint64 }

// stretches lays memory out as virtax-vmm 0.1.24 does on x86-64: the first 3 GiB from address 0, the rest from 4 GiB,
// and memory the machine can grow into from the next whole GiB after that.
func stretches(size, growth uint64) []stretch {
	const lowEnd, high, gib = 3 << 30, 4 << 30, 1 << 30
	low := min(size, lowEnd)
	out, top := []stretch{{0, low, 0}}, uint64(high)
	if size > low {
		out, top = append(out, stretch{high, size - low, low}), high+size-low
	}
	if growth > 0 {
		out = append(out, stretch{(top + gib - 1) / gib * gib, growth, size})
	}
	return out
}

// Kept gives the place in the machine's memory that a guest physical address has.
func (m *memory) Kept(at uint64) (uint64, bool) {
	for _, s := range m.stretches {
		if at >= s.at && at-s.at < s.size {
			return at - s.at + s.kept, true
		}
	}
	return 0, false // a hole, or a device
}

// Address gives the guest physical address of a place in the machine's memory.
func (m *memory) Address(kept uint64) (uint64, bool) {
	for _, s := range m.stretches {
		if kept >= s.kept && kept-s.kept < s.size {
			return kept - s.kept + s.at, true
		}
	}
	return 0, false
}

var zeros = make([]byte, pageSize)

// page gives one page by its number in guest physical memory.
func (m *memory) page(number uint64) []byte {
	if b := m.pages[number]; b != nil {
		return b
	}
	at, ok := m.Kept(number * pageSize)
	if !ok {
		return zeros
	}
	for _, r := range m.regions {
		if at < r.At || at >= r.At+r.Size {
			continue
		}
		b := make([]byte, pageSize)
		if _, err := r.ReadAt(b, int64(at-r.At)); err != nil {
			if m.failed == nil {
				m.failed = err
			}
			return zeros
		}
		if len(m.pages) > 1<<17 {
			clear(m.pages)
		}
		m.pages[number] = b
		return b
	}
	return zeros // memory it can grow into and never had
}

func (m *memory) entry(table uint64, index uint64) uint64 {
	return le.Uint64(m.page(table / pageSize)[index*8:])
}

// physical translates a virtual address through the kernel's page tables.
func (m *memory) physical(virtual uint64) (uint64, bool) {
	at := m.root
	for shift := 39; ; shift -= 9 {
		e := m.entry(at, virtual>>shift&511)
		if e&present == 0 {
			return 0, false
		}
		if shift == 12 || (shift < 39 && e&large != 0) {
			mask := uint64(1)<<shift - 1
			return e&address&^mask | virtual&mask, true
		}
		at = e & address
	}
}

func (m *memory) read(virtual uint64, n int) []byte {
	out := make([]byte, n)
	for done := 0; done < n; {
		at := virtual + uint64(done)
		step := min(pageSize-int(at%pageSize), n-done)
		if p, ok := m.physical(at); ok {
			copy(out[done:done+step], m.page(p / pageSize)[p%pageSize:])
		}
		done += step
	}
	return out
}

func (m *memory) u64(virtual uint64) uint64 {
	if virtual%pageSize <= pageSize-8 {
		if p, ok := m.physical(virtual); ok {
			return le.Uint64(m.page(p / pageSize)[p%pageSize:])
		}
		return 0
	}
	return le.Uint64(m.read(virtual, 8))
}

func (m *memory) u32(virtual uint64) uint32 { return le.Uint32(m.read(virtual, 4)) }
func (m *memory) u16(virtual uint64) uint16 { return le.Uint16(m.read(virtual, 2)) }

// text reads a string that ends with a zero byte.
func (m *memory) text(virtual uint64, limit int) string {
	if virtual == 0 {
		return ""
	}
	s, _, _ := strings.Cut(string(m.read(virtual, limit)), "\x00")
	return s
}

// processor is what a walk needs of a virtual processor's state.
type processor struct {
	cr3, lstar uint64
}

// machine is what a walk needs of a point's VMM state.
type machine struct {
	memory, growth uint64
	processors     []processor
}

// machineOf reads a VMM state: a protobuf message after eight bytes of magic and four of version. One of another format
// or for another kind of processor is unknown. One of this format that is not all there is damaged. If only a running
// kernel is missing, that is unknown too, and the machine is given all the same: how much memory it had is known.
func machineOf(state []byte) (*machine, error) {
	const magic, version = "virtax-s", 1
	if n := min(len(state), len(magic)); string(state[:n]) != magic[:n] {
		return nil, fmt.Errorf("%w: its processor state has another format", ErrUnknown)
	}
	if len(state) < len(magic)+4 {
		return nil, errCut
	}
	if v := le.Uint32(state[len(magic):]); v != version {
		return nil, fmt.Errorf("%w: its processor state has version %d of the format, and not %d", ErrUnknown, v, version)
	}
	const lstar = 0xC0000082
	out := &machine{}
	var cpus, found uint64
	seen := map[uint64]bool{}
	err := fields(state[len(magic)+4:], func(number, value uint64, vcpu []byte) error {
		seen[number] = true
		switch {
		case number == 1 && value != 0:
			return fmt.Errorf("%w: it is not an x86-64 machine", ErrUnknown)
		case number == 2:
			cpus = value
		case number == 3:
			out.memory = value
		case number == 11:
			out.growth = value
		}
		if number != 4 || vcpu == nil {
			return nil
		}
		found++
		var p processor
		registers := false
		if err := fields(vcpu, func(number, _ uint64, b []byte) error {
			switch {
			case number == 4: // struct kvm_sregs
				if len(b) < 248 {
					return errCut
				}
				registers, p.cr3 = true, le.Uint64(b[240:])
			case number == 9: // an MSR: its index and its value
				var index, value uint64
				if err := fields(b, func(number, x uint64, _ []byte) error {
					switch number {
					case 1:
						index = x
					case 2:
						value = x
					}
					return nil
				}); err != nil {
					return err
				}
				if index == lstar {
					p.lstar = value
				}
			}
			return nil
		}); err != nil {
			return err
		}
		if !registers {
			return fmt.Errorf("%w: a processor has no registers", ErrDamaged)
		}
		if p.cr3 != 0 && p.lstar != 0 {
			out.processors = append(out.processors, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// virtax-vmm writes all of these, whatever the machine, so a state that was cut where a field ends lacks some of them.
	// Only a cut after the last of them is not noticed here. The pool's checksum and the hash in evidence are of all of it.
	if cpus == 0 || found != cpus || out.memory == 0 || !seen[5] || !seen[6] || !seen[10] {
		return nil, errCut
	}
	if len(out.processors) == 0 {
		return out, fmt.Errorf("%w: none of its processors runs one", ErrUnknown)
	}
	return out, nil
}

var errCut = fmt.Errorf("%w: its processor state is cut short", ErrDamaged)

// fields walks one protobuf message without its schema.
func fields(b []byte, do func(number, value uint64, bytes []byte) error) error {
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			return errCut
		}
		b = b[n:]
		var value uint64
		var part []byte
		switch key & 7 {
		case 0:
			if value, n = binary.Uvarint(b); n <= 0 {
				return errCut
			}
			b = b[n:]
		case 1:
			if len(b) < 8 {
				return errCut
			}
			value, b = le.Uint64(b), b[8:]
		case 5:
			if len(b) < 4 {
				return errCut
			}
			value, b = uint64(le.Uint32(b)), b[4:]
		case 2:
			size, n := binary.Uvarint(b)
			if n <= 0 || size > uint64(len(b)-n) {
				return errCut
			}
			part, b = b[n:n+int(size)], b[n+int(size):]
		default:
			return errCut
		}
		if err := do(key>>3, value, part); err != nil {
			return err
		}
	}
	return nil
}
