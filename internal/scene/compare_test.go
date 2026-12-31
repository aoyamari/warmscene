package scene

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aoyamari/warmscene/internal/chain"
	"github.com/aoyamari/warmscene/internal/ext4test"
	"github.com/aoyamari/warmscene/internal/guest"
	"github.com/aoyamari/warmscene/internal/guesttest"
	"github.com/aoyamari/warmscene/internal/pool"
)

const memoryBytes = 16 * pool.PageSize

// two is a machine at two moments, A and B, that has a disk with a filesystem on it and runs no kernel anyone knows.
type two struct {
	folder string
	points map[string]*chain.Point
	states map[string][]byte
	broken int64 // where a page of the memory begins that cannot be read, in the file it is in
}

var errBroken = errors.New("this cannot be read")

// file is a layer's copy with a page in it that cannot be read.
type file struct {
	*bytes.Reader
	broken int64
}

func (f file) ReadAt(out []byte, at int64) (int, error) {
	if at < f.broken+pool.PageSize && f.broken < at+int64(len(out)) {
		return 0, errBroken
	}
	return f.Reader.ReadAt(out, at)
}

type twoStore struct {
	pool.Copies
	two *two
}

func (s *twoStore) State(id string) ([]byte, error) { return s.two.states[id], nil }

func (w *two) Points(ids []string, _ *Timer) (map[string]*chain.Point, Store, error) {
	out := map[string]*chain.Point{}
	for _, id := range ids {
		out[id] = w.points[id]
	}
	return out, &twoStore{two: w, Copies: pool.Copies{File: func(name string) (pool.File, error) {
		b, err := os.ReadFile(filepath.Join(w.folder, name))
		if w.broken > 0 && strings.HasPrefix(name, "memory") {
			return file{bytes.NewReader(b), w.broken}, err
		}
		return bytes.NewReader(b), err
	}}}, nil
}

// layer writes the copy of a layer that has one run.
func (w *two) layer(t *testing.T, name string, content []byte) {
	t.Helper()
	all := slices.Clone(content)
	for _, x := range []uint64{0, uint64(len(content)), 0, 1, uint64(len(content))} { // the run, and where its table is
		all = binary.LittleEndian.AppendUint64(all, x)
	}
	if err := os.WriteFile(filepath.Join(w.folder, name), append(all, "WSLAYER1"...), 0o600); err != nil {
		t.Fatal(err)
	}
}

// machine makes them from what the disk holds at each.
func machine(t *testing.T, a, b []byte) *two {
	t.Helper()
	w := &two{folder: t.TempDir(), points: map[string]*chain.Point{}, states: map[string][]byte{"A": []byte("no known state"), "B": []byte("no known state")}}
	memory := make([]byte, memoryBytes)
	w.layer(t, "memory a", memory)
	memory[5*pool.PageSize] = 1
	w.layer(t, "memory b", memory)
	w.layer(t, "disk a", a)
	w.layer(t, "disk b", b)
	for i, id := range []string{"A", "B"} {
		w.points[id] = &chain.Point{ID: id,
			Memory: []chain.Region{{Size: memoryBytes, Layers: []string{"memory a", "memory b"}[:i+1]}},
			Disks:  []chain.Disk{{Name: "data", Size: uint64(len(a)), Layers: []string{"disk a", "disk b"}[:i+1]}},
		}
	}
	return w
}

// changedDisk is a disk before and after something wrote to /old and /new on it.
func changedDisk() (before, after []byte) {
	before, after = ext4test.Tiny(), ext4test.Tiny()
	after[8*ext4test.BlockSize], after[12*ext4test.BlockSize] = 1, 1
	return before, after
}

func TestCompare(t *testing.T) {
	d, err := Compare(machine(t, ext4test.Tiny(), ext4test.Tiny()), "A", "B")
	if err != nil || len(d.Pages) != 1 || len(d.Disks[0].Blocks) != 0 {
		t.Fatalf("%+v, %v", d, err)
	}
	if d, err = Compare(machine(t, ext4test.Tiny(), ext4test.Tiny()), "B", "A"); err == nil {
		t.Errorf("compared the later point with the older one: %+v", d)
	}
}

func TestCompareRefusesOnePointTwice(t *testing.T) {
	for _, id := range []string{"A", "B"} {
		if _, err := Compare(machine(t, ext4test.Tiny(), ext4test.Tiny()), id, id); err == nil || !strings.Contains(err.Error(), "both points are "+id) {
			t.Errorf("%s and %s: %v", id, id, err)
		}
	}
}

func TestCompareRefusesNoMemory(t *testing.T) {
	w := machine(t, ext4test.Tiny(), ext4test.Tiny())
	w.points["A"].Memory, w.points["B"].Memory = nil, nil
	if _, err := Compare(w, "A", "B"); err == nil || !strings.Contains(err.Error(), "has no memory") {
		t.Error(err)
	}
	if _, _, err := Kernel(w, "A"); err == nil || !strings.Contains(err.Error(), "has no memory") {
		t.Error(err)
	}
}

// stateOf is a processor state of a machine with so many bytes of memory.
func stateOf(memory uint64) []byte {
	field := func(number uint64, b []byte) []byte {
		return append(binary.AppendUvarint(binary.AppendUvarint(nil, number<<3|2), uint64(len(b))), b...)
	}
	registers := make([]byte, 312)
	registers[241] = 0x10 // the first page table is at 0x1000
	entry := binary.AppendUvarint(append(binary.AppendUvarint([]byte{1 << 3}, 0xC0000082), 2<<3), 0xffffffff81000080)
	out := binary.AppendUvarint([]byte("virtax-s\x01\x00\x00\x00\x10\x01\x18"), memory) // one processor
	out = append(out, field(4, append(field(4, registers), field(9, entry)...))...)
	return append(append(append(out, field(5, []byte("chips"))...), field(6, []byte("serial"))...), 10<<3, 1)
}

// A processor state that is not all there is damage too, wherever it was cut. With the whole of it, and with one that is
// in another format, there is only a kernel nobody knows, and the pages can be compared.
func TestDamagedState(t *testing.T) {
	w := machine(t, ext4test.Tiny(), ext4test.Tiny())
	whole := stateOf(memoryBytes)
	for name, state := range map[string][]byte{"whole": whole, "another format": []byte("no known state"), "a later version": append([]byte("virtax-s\x02"), whole[9:]...)} {
		w.states["A"], w.states["B"] = whole, state
		d, err := Compare(w, "A", "B")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if d.B.Kernel != nil || d.B.KernelReason == "" || len(d.Pages) != 1 {
			t.Errorf("%s: %q, %d pages", name, d.B.KernelReason, len(d.Pages))
		}
		if _, _, err := Kernel(w, "B"); err == nil || errors.Is(err, guest.ErrDamaged) || !strings.Contains(err.Error(), d.B.KernelReason) {
			t.Errorf("%s, and nothing to compare: %v", name, err)
		}
	}
	for n := range len(whole) {
		w.states["A"], w.states["B"] = whole, whole[:n]
		if _, err := Compare(w, "A", "B"); !errors.Is(err, guest.ErrDamaged) {
			t.Fatalf("the later one is cut to %d bytes: %v", n, err)
		}
		if _, _, err := Kernel(w, "B"); !errors.Is(err, guest.ErrDamaged) {
			t.Fatalf("cut to %d bytes, and nothing to compare: %v", n, err)
		}
		w.states["A"], w.states["B"] = whole[:n], whole
		if _, err := Compare(w, "A", "B"); !errors.Is(err, guest.ErrDamaged) {
			t.Fatalf("the older one is cut to %d bytes: %v", n, err)
		}
	}
}

// A point that lost a part of its memory is damaged. It is no point of a machine with an unknown kernel.
func TestCompareRefusesMemoryThatIsNotAllThere(t *testing.T) {
	w := machine(t, ext4test.Tiny(), ext4test.Tiny())
	w.states["A"], w.states["B"] = stateOf(memoryBytes), stateOf(memoryBytes)
	if d, err := Compare(w, "A", "B"); err != nil || d.A.KernelReason == "" {
		t.Fatalf("with all of it: %v", err)
	}
	w.states["B"] = stateOf(memoryBytes + pool.PageSize)
	if _, err := Compare(w, "A", "B"); !errors.Is(err, guest.ErrIncomplete) {
		t.Errorf("a page is missing: %v", err)
	}
	if _, _, err := Kernel(w, "B"); !errors.Is(err, guest.ErrIncomplete) {
		t.Errorf("a page is missing, and nothing to compare: %v", err)
	}

	// Nor is it one of a machine that had not started: that its processor runs no kernel does not make it whole.
	w.states["A"], w.states["B"] = guesttest.State(memoryBytes, false), guesttest.State(memoryBytes, false)
	if d, err := Compare(w, "A", "B"); err != nil || d.B.KernelReason == "" || len(d.Pages) != 1 {
		t.Fatalf("no kernel runs, with all of it: %v", err)
	}
	for _, short := range []string{"A", "B"} {
		w.states["A"], w.states["B"] = guesttest.State(memoryBytes, false), guesttest.State(memoryBytes, false)
		w.states[short] = guesttest.State(memoryBytes+pool.PageSize, false)
		if _, err := Compare(w, "A", "B"); !errors.Is(err, guest.ErrIncomplete) {
			t.Errorf("no kernel runs, and a page of %s is missing: %v", short, err)
		}
		if _, _, err := Kernel(w, short); !errors.Is(err, guest.ErrIncomplete) {
			t.Errorf("no kernel runs, a page of %s is missing, and nothing to compare: %v", short, err)
		}
	}
}

// TestFilesystemsNotRead is a disk whose filesystem can be read at one of the points only. Every changed block still has
// a row, and no file is called new because nobody could look for it before.
func TestFilesystemsNotRead(t *testing.T) {
	before, after := changedDisk()
	rows := func(a, b []byte) (map[string]string, *Summary, *Diff) {
		t.Helper()
		d, err := Compare(machine(t, a, b), "A", "B")
		if err != nil {
			t.Fatal(err)
		}
		s, out, blocks := Summarize(d, nil), map[string]string{}, 0
		for _, r := range s.Rows {
			out[r.Name] = r.Status
			blocks += r.Blocks
		}
		if blocks != len(d.Disks[0].Blocks) || blocks != s.Blocks {
			t.Errorf("%d blocks changed, and the rows have %d", len(d.Disks[0].Blocks), blocks)
		}
		return out, s, d
	}
	if got, _, _ := rows(before, after); got["/old"] != "changed" || got["/new"] != "changed" {
		t.Errorf("both can be read: %v", got)
	}

	broken := slices.Clone(before)
	broken[1024+0x38] = 0
	got, _, d := rows(broken, after)
	if got["/old"] != "changed" || got["/new"] != "changed" {
		t.Errorf("the older one cannot be read: %v", got)
	}
	for name, status := range got {
		if status == "new" || status == "removed" || status == "renamed" {
			t.Errorf("the older one cannot be read, and %s is %s", name, status)
		}
	}
	if d.A.Disks[0].Reason == "" || d.B.Disks[0].Reason != "" {
		t.Errorf("%q, %q", d.A.Disks[0].Reason, d.B.Disks[0].Reason)
	}

	broken = slices.Clone(after)
	broken[1024+0x38] = 0
	if got, _, _ = rows(before, broken); got["/old"] != "" || len(got) != 2 {
		t.Errorf("the later one cannot be read: %v", got)
	}
}

// A file whose page changed in memory goes by what the disks say of it, and at the older point they say nothing.
func TestCachedFileOfAFilesystemNotRead(t *testing.T) {
	before, after := ext4test.Tiny(), ext4test.Tiny()
	before[1024+0x38], after[8*ext4test.BlockSize] = 0, 1
	d, err := Compare(machine(t, before, after), "A", "B")
	if err != nil {
		t.Fatal(err)
	}
	d.A.Kernel, d.B.Kernel = &guest.Kernel{}, &guest.Kernel{}
	for path, want := range map[string]string{"/old": "/old", "/new": "files read from the disks", "/none": "files read from the disks"} {
		d.Pages[0].Now = guest.Page{Kind: guest.KindFile, File: &guest.Cached{Path: path, Device: "vda", Filesystem: "ext4"}}
		if r := Summarize(d, nil).PageRows[0]; r.Name != want || r.Status == "new" {
			t.Errorf("%s: %+v", path, r)
		}
	}
}
