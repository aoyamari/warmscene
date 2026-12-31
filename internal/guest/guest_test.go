package guest

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"testing"
)

// The tables below make a guest of 16 pages whose page tables map a few addresses, among them one that lies above a
// hole in physical memory.

func tables() []Region {
	low := make([]byte, 16*pageSize)
	high := bytes.Repeat([]byte("above the hole! "), pageSize/16)
	set := func(table, index, entry uint64) { le.PutUint64(low[table*pageSize+index*8:], entry) }
	const virtual = 0xffff888000403000
	set(1, virtual>>39&511, 2*pageSize|present)
	set(2, virtual>>30&511, 3*pageSize|present|noExec)
	set(3, virtual>>21&511, 4*pageSize|present)
	set(4, virtual>>12&511, 5*pageSize|present|writable|noExec)
	set(4, virtual>>12&511+1, 1<<32|present)
	set(3, virtual>>21&511+1, 0x200000|present|large)
	copy(low[5*pageSize+pageSize-4:], "over")
	return []Region{{0, uint64(len(low)), bytes.NewReader(low)}, {3 << 30, pageSize, bytes.NewReader(high)}}
}

func TestStretches(t *testing.T) {
	const gib = 1 << 30
	for _, c := range []struct {
		size, growth uint64
		want         []stretch
	}{
		{gib, 0, []stretch{{0, gib, 0}}},
		{3 * gib, 0, []stretch{{0, 3 * gib, 0}}},
		{4 * gib, 0, []stretch{{0, 3 * gib, 0}, {4 * gib, gib, 3 * gib}}},
		{gib, gib, []stretch{{0, gib, 0}, {4 * gib, gib, gib}}},
		{4*gib + 4096, 2 * gib, []stretch{{0, 3 * gib, 0}, {4 * gib, gib + 4096, 3 * gib}, {6 * gib, 2 * gib, 4*gib + 4096}}},
	} {
		m := memory{stretches: stretches(c.size, c.growth)}
		if !slices.Equal(m.stretches, c.want) {
			t.Errorf("%d + %d: %v", c.size, c.growth, m.stretches)
		}
		for kept := uint64(0); kept < c.size+c.growth; kept += gib/4 + 4096 {
			at, ok := m.Address(kept)
			back, again := m.Kept(at)
			if !ok || !again || back != kept {
				t.Errorf("%d + %d: %#x is at %#x and comes back as %#x", c.size, c.growth, kept, at, back)
			}
		}
		if _, ok := m.Kept(3*gib + 4096); ok {
			t.Error("there is memory in the hole")
		}
		if _, ok := m.Address(c.size + c.growth); ok {
			t.Error("there is memory past the end")
		}
	}
}

func TestPhysical(t *testing.T) {
	m := &memory{regions: tables(), stretches: stretches(3<<30+pageSize, 0), pages: map[uint64][]byte{}, root: pageSize}
	const virtual = 0xffff888000403000
	for _, c := range []struct {
		virtual, physical uint64
		ok                bool
	}{
		{virtual, 5 * pageSize, true},
		{virtual + 0x123, 5*pageSize + 0x123, true},
		{virtual + pageSize, 1 << 32, true},
		{virtual + 2*pageSize, 0, false},
		{virtual&^0x1fffff + 0x200000 + 0x54321, 0x254321, true}, // a page of 2 MiB
		{0x1000, 0, false},
	} {
		if got, ok := m.physical(c.virtual); got != c.physical || ok != c.ok {
			t.Errorf("%#x: got %#x, %v", c.virtual, got, ok)
		}
	}
	if got := m.read(virtual+pageSize-4, 9); string(got) != "overabove" {
		t.Errorf("a read over two pages gave %q", got)
	}
	if m.failed != nil {
		t.Error(m.failed)
	}
}

// A file is the one the older point had if its inode is in the same place, with the same number and filesystem.
func TestHad(t *testing.T) {
	known, err := layouts()
	if err != nil {
		t.Fatal(err)
	}
	const inode, number, super = 0xffff888000403100, 77, 0xffff888000405000
	regions := tables()
	low := make([]byte, regions[0].Size)
	if _, err := regions[0].ReadAt(low, 0); err != nil {
		t.Fatal(err)
	}
	le.PutUint64(low[5*pageSize+0x100+known[0].of("inode.i_ino"):], number)
	le.PutUint64(low[5*pageSize+0x100+known[0].of("inode.i_sb"):], super)
	regions[0].ReaderAt = bytes.NewReader(low)
	k := &Kernel{layout: known[0], memory: memory{regions: regions, stretches: stretches(3<<30+pageSize, 0), pages: map[uint64][]byte{}, root: pageSize}}
	for name, c := range map[string]struct {
		file Cached
		want bool
	}{
		"the same":           {Cached{inode: inode, Number: number, super: super}, true},
		"another number":     {Cached{inode: inode, Number: number + 1, super: super}, false},
		"another filesystem": {Cached{inode: inode, Number: number, super: super + 8}, false},
		"another place":      {Cached{inode: inode + 0x400, Number: number, super: super}, false},
		"no memory there":    {Cached{inode: 0xffff888000405100, Number: number, super: super}, false},
	} {
		if got := k.Had(&c.file); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func message(parts ...any) []byte {
	var out []byte
	for i := 0; i < len(parts); i += 2 {
		number := uint64(parts[i].(int))
		switch v := parts[i+1].(type) {
		case uint64:
			out = binary.AppendUvarint(binary.AppendUvarint(out, number<<3), v)
		case []byte:
			out = append(binary.AppendUvarint(binary.AppendUvarint(out, number<<3|2), uint64(len(v))), v...)
		}
	}
	return out
}

func vmm(cr3, lstar uint64) []byte {
	sregs := make([]byte, 312)
	le.PutUint64(sregs[240:], cr3)
	cpu := message(1, uint64(0), 4, sregs, 9, message(1, uint64(0x10), 2, uint64(7)), 9, message(1, uint64(0xC0000082), 2, lstar))
	return stateOf(1, 16*pageSize, cpu)
}

// stateOf is a state with what virtax-vmm always writes: so many processors, the memory, each processor, the chips, the
// old devices, and how many processors there can be.
func stateOf(cpus, memory uint64, processors ...[]byte) []byte {
	out := append([]byte("virtax-s\x01\x00\x00\x00"), message(2, cpus, 3, memory)...)
	for _, p := range processors {
		out = append(out, message(4, p)...)
	}
	return append(out, message(5, []byte("chips"), 6, []byte("serial"), 10, max(cpus, 1))...)
}

func TestMachine(t *testing.T) {
	state := vmm(0x1234000, 0xffffffff81000080)
	of, err := machineOf(state)
	if err != nil {
		t.Fatal(err)
	}
	got := of.processors
	if len(got) != 1 || got[0].cr3 != 0x1234000 || got[0].lstar != 0xffffffff81000080 || of.memory != 16*pageSize {
		t.Fatalf("%+v", of)
	}
	for n := range len(state) { // cut anywhere, it is damaged and nothing panics
		if _, err := machineOf(state[:n]); !errors.Is(err, ErrDamaged) || errors.Is(err, ErrUnknown) {
			t.Fatalf("cut to %d bytes: %v", n, err)
		}
	}
}

// A state that cannot be what virtax-vmm writes is damaged. One that something else wrote is unknown, and so is one of a
// machine that runs no kernel: with those the pages can still be compared.
func TestMachineDamagedOrUnknown(t *testing.T) {
	const cr3, lstar = 0x1234000, 0xffffffff81000080
	sregs := func(size int, cr3 uint64) []byte {
		b := make([]byte, max(size, 248))
		le.PutUint64(b[240:], cr3)
		return b[:size]
	}
	entry := message(1, uint64(0xC0000082), 2, uint64(lstar))
	cpu, stopped := message(4, sregs(312, cr3), 9, entry), message(4, sregs(312, 0))
	other := func(at int, b byte) []byte {
		state := vmm(cr3, lstar)
		state[at] = b
		return state
	}
	arm := append([]byte("virtax-s\x01\x00\x00\x00"), message(1, uint64(1), 2, uint64(1), 3, uint64(pageSize), 4, message(12, []byte("a register")))...)
	for name, c := range map[string]struct {
		state []byte
		want  error
	}{
		"one processor":                       {stateOf(1, pageSize, cpu), nil},
		"two, and one is not started":         {stateOf(2, pageSize, cpu, stopped), nil},
		"another magic":                       {other(0, 'V'), ErrUnknown},
		"another end of the magic":            {other(7, 'S'), ErrUnknown},
		"a later version":                     {other(8, 2), ErrUnknown},
		"another format, and short":           {[]byte("VMSTATE"), ErrUnknown},
		"another kind of processor":           {arm, ErrUnknown},
		"no kernel is running":                {stateOf(1, pageSize, stopped), ErrUnknown},
		"nothing":                             {nil, ErrDamaged},
		"half of the magic":                   {[]byte("virt"), ErrDamaged},
		"no memory":                           {stateOf(1, 0, cpu), ErrDamaged},
		"no processors":                       {stateOf(0, pageSize), ErrDamaged},
		"a processor too few":                 {stateOf(2, pageSize, cpu), ErrDamaged},
		"a processor without registers":       {stateOf(1, pageSize, message(9, entry)), ErrDamaged},
		"a processor whose registers are cut": {stateOf(1, pageSize, message(4, sregs(200, cr3), 9, entry)), ErrDamaged},
		"no field after the processors":       {append([]byte("virtax-s\x01\x00\x00\x00"), message(2, uint64(1), 3, uint64(pageSize), 4, cpu)...), ErrDamaged},
	} {
		_, err := machineOf(c.state)
		if c.want == nil && err != nil || c.want != nil && !errors.Is(err, c.want) || errors.Is(err, ErrUnknown) && errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOpenRefusesAnotherKernel(t *testing.T) {
	known, err := layouts()
	if err != nil || len(known) == 0 {
		t.Fatal(known, err)
	}
	state := vmm(pageSize, known[0].symbol("entry_SYSCALL_64"))
	if _, err := Open(tables(), state); !errors.Is(err, ErrUnknown) {
		t.Errorf("got %v", err)
	}
	// A page that cannot be read is no sign of another kernel.
	damaged := errors.New("damaged")
	regions := tables()
	regions[0].ReaderAt = fails{damaged}
	if _, err := Open(regions, state); !errors.Is(err, damaged) || errors.Is(err, ErrUnknown) {
		t.Errorf("with memory that cannot be read: %v", err)
	}
}

// Memory that is not all there is damage, and no reason to call the kernel unknown.
func TestOpenRefusesMemoryWithGaps(t *testing.T) {
	const all = 16 * pageSize
	state, stopped := vmm(pageSize, 0xffffffff81000080), vmm(0, 0)
	part := func(at, size uint64) Region { return Region{at, size, bytes.NewReader(make([]byte, size))} }
	for name, regions := range map[string][]Region{
		"nothing":             nil,
		"no beginning":        {part(pageSize, all-pageSize)},
		"no end":              {part(0, all-pageSize)},
		"a gap in the middle": {part(0, 4*pageSize), part(5*pageSize, all-5*pageSize)},
	} {
		for how, state := range map[string][]byte{"": state, ", and no kernel is running": stopped} {
			if _, err := Open(regions, state); !errors.Is(err, ErrIncomplete) || errors.Is(err, ErrUnknown) {
				t.Errorf("%s%s: %v", name, how, err)
			}
		}
	}
	if _, err := Open([]Region{part(0, all)}, stopped); !errors.Is(err, ErrUnknown) || errors.Is(err, ErrIncomplete) {
		t.Errorf("all there, and no kernel is running: %v", err)
	}
	// In whatever order the parts come, they are all there.
	if _, err := Open([]Region{part(8*pageSize, all-8*pageSize), part(0, 8*pageSize)}, state); !errors.Is(err, ErrUnknown) {
		t.Errorf("all there, the last part first: %v", err)
	}
	// Two that have the same place, or one of nothing, are no list of parts, even if together they cover all there is.
	for name, regions := range map[string][]Region{
		"the same twice":              {part(0, all), part(0, all)},
		"one page in two":             {part(0, 8*pageSize), part(7*pageSize, all-7*pageSize)},
		"one inside another":          {part(0, all), part(4*pageSize, pageSize)},
		"an empty one at the end":     {part(0, all), {all, 0, bytes.NewReader(nil)}},
		"an empty one in the middle":  {part(0, all), {4 * pageSize, 0, bytes.NewReader(nil)}},
		"one that ends before itself": {part(0, all), {all, 1<<64 - all + 1, bytes.NewReader(nil)}},
	} {
		if _, err := Open(regions, state); !errors.Is(err, ErrDamaged) || errors.Is(err, ErrUnknown) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

type fails struct{ err error }

func (f fails) ReadAt([]byte, int64) (int, error) { return 0, f.err }

// TestLayouts checks every table in kernels/ for what each name needs to be.
func TestLayouts(t *testing.T) {
	known, err := layouts()
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range known {
		if len(l.banner) < 40 || l.banner[:14] != "Linux version " {
			t.Errorf("%s: banner %q", l.name, l.banner)
		}
		for name, v := range l.symbols {
			if v < l.symbol("_text") || v > l.symbol("_end") {
				t.Errorf("%s: %s is outside the kernel's image", l.name, name)
			}
		}
		for name, v := range l.offsets {
			if v > 16384 {
				t.Errorf("%s: %s is %d", l.name, name, v)
			}
		}
	}
}
