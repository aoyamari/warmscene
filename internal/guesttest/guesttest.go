// Package guesttest makes the memory of a small machine that runs the kernel Warmscene knows, and the state of its
// processor, for tests. It takes the kernel's addresses and offsets from the table in kernels/, and shares no code with
// the package that reads them.
package guesttest

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	pageSize = 4096
	pages    = 768
	direct   = 0xffff888000000000 // where the kernel sees all of the machine's memory
	present  = 3                  // and writable
	large    = 1 << 7
)

var le = binary.LittleEndian

// Machine is a machine with one process and one disk, vda, that is mounted on /disk.
type Machine struct {
	Memory []byte
	State  []byte
	Maps   []Map // the pages of the process, in the order of the pages
	// Super is the page of the memory that has the name of the disk. It is far from all the rest, and only who asks where
	// the disks are mounted needs it.
	Super int
}

// PID and Name are of the process.
const (
	PID  = 7
	Name = "shop"
)

// Map is a page in the address space of the process, both by their numbers.
type Map struct{ Virtual, Physical uint64 }

type maker struct {
	t       testing.TB
	memory  []byte
	next    uint64 // the first page nothing is in yet
	root    uint64
	numbers map[string]uint64 // symbols and offsets
}

// New makes the machine. Its process has a few pages, or a thousand more.
func New(t testing.TB, more bool) *Machine {
	t.Helper()
	m := &maker{t: t, memory: make([]byte, pages*pageSize), next: 1, numbers: map[string]uint64{}}
	banner := m.table()
	m.root = m.page(1)
	for n := range uint64(pages) {
		m.entry(m.root, direct+n*pageSize, 12, n*pageSize|present)
	}
	copy(m.memory[m.image("linux_banner", 1):], banner+"\n")
	m.u64(m.image("vmemmap_base", 1), 0xffffea0000000000)

	const super = pages - 50
	for n := pageSize * pages / 3; n < len(m.memory); n++ {
		m.memory[n] = 0xEE // of no meaning, so that the page of the superblock is far away in a copy without zeros too
	}
	clear(m.memory[super*pageSize:][:pageSize])
	copy(m.memory[super*pageSize+m.of("super_block.s_id"):], "vda")

	root, folder, mount, space, proxy := m.page(1), m.page(1), m.page(1), m.page(1), m.page(1)
	copy(m.memory[root+1024:], "/\x00disk")
	for at, name := range map[uint64]uint64{root: root + 1024, folder: root + 1026} { // the top directory of the disk, and the one it is mounted on
		m.set(at, "dentry.d_name.name", direct+name)
		m.set(at, "dentry.d_parent", direct+root)
	}
	above := m.page(1)
	m.set(above, "mount.mnt_parent", direct+above)
	m.u64(above+m.of("mount.mnt")+m.of("vfsmount.mnt_root"), direct+root)
	m.set(mount, "mount.mnt_parent", direct+above)
	m.set(mount, "mount.mnt_mountpoint", direct+folder)
	top := m.page(1)
	m.set(top, "dentry.d_parent", direct+top)
	m.u64(mount+m.of("mount.mnt")+m.of("vfsmount.mnt_root"), direct+top)
	m.u64(mount+m.of("mount.mnt")+m.of("vfsmount.mnt_sb"), direct+super*pageSize)
	m.set(space, "mnt_namespace.mounts", direct+mount+m.of("mount.mnt_node"))
	m.set(proxy, "nsproxy.mnt_ns", direct+space)

	first, task, mm, number := m.image("init_task", 2), m.page(1), m.page(1), m.page(1)
	m.set(first, "task_struct.tasks", direct+task+m.of("task_struct.tasks"))
	m.set(task, "task_struct.tasks", m.of("init_task")+m.of("task_struct.tasks"))
	m.set(task, "task_struct.pid", PID)
	copy(m.memory[task+m.of("task_struct.comm"):], Name)
	m.set(task, "task_struct.mm", direct+mm)
	m.set(task, "task_struct.nsproxy", direct+proxy)
	m.set(task, "task_struct.thread_pid", direct+number)
	m.u64(number+m.of("pid.numbers")+m.of("upid.nr"), PID)

	out := &Machine{Super: super, State: State(uint64(len(m.memory)), true)}
	own := m.page(1)
	m.set(mm, "mm_struct.pgd", direct+own)
	for n := range uint64(3) {
		x := Map{0x400 + n, m.page(1) / pageSize}
		m.entry(own, x.Virtual*pageSize, 12, x.Physical*pageSize|present)
		out.Maps = append(out.Maps, x)
	}
	for n := range uint64(2) {
		if !more {
			break
		}
		x := Map{0x40000 + n<<9, 0x1000 + n<<9} // 512 pages in one entry
		m.entry(own, x.Virtual*pageSize, 21, x.Physical*pageSize|present|large)
		for i := range uint64(512) {
			out.Maps = append(out.Maps, Map{x.Virtual + i, x.Physical + i})
		}
	}
	if m.next > pages/3 {
		t.Fatal("the machine has too little memory")
	}
	out.Memory = m.memory
	return out
}

// State is a processor state as virtax-vmm writes it, of a machine with one processor and so many bytes of memory. The
// processor runs a kernel, or has not been started.
func State(memory uint64, runs bool) []byte {
	field := func(to []byte, number uint64, b []byte) []byte {
		return append(binary.AppendUvarint(binary.AppendUvarint(to, number<<3|2), uint64(len(b))), b...)
	}
	registers, entry := make([]byte, 312), uint64(0)
	if runs {
		le.PutUint64(registers[240:], pageSize) // the first page table
		entry = 0xffffffff81000080              // where the kernel is entered
	}
	cpu := field(field(nil, 4, registers), 9, binary.AppendUvarint(append(binary.AppendUvarint([]byte{1 << 3}, 0xC0000082), 2<<3), entry))
	out := binary.AppendUvarint([]byte("virtax-s\x01\x00\x00\x00\x10\x01\x18"), memory)
	return append(field(field(field(out, 4, cpu), 5, []byte("chips")), 6, []byte("serial")), 10<<3, 1)
}

// table reads what kernels/ says, and gives the line the kernel prints about itself.
func (m *maker) table() (banner string) {
	folder, err := os.Getwd()
	if err != nil {
		m.t.Fatal(err)
	}
	for ; ; folder = filepath.Dir(folder) {
		if _, err := os.Stat(filepath.Join(folder, "go.mod")); err == nil {
			break
		}
		if folder == filepath.Dir(folder) {
			m.t.Fatal("no kernels/ to be found")
		}
	}
	found, err := filepath.Glob(filepath.Join(folder, "internal/guest/kernels/*.txt"))
	if err != nil || len(found) == 0 {
		m.t.Fatal("no kernels/ to be found", err)
	}
	b, err := os.ReadFile(found[0])
	if err != nil {
		m.t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		kind, rest, _ := strings.Cut(line, " ")
		if kind == "banner" {
			banner = rest
			continue
		}
		name, text, _ := strings.Cut(rest, " ")
		if m.numbers[name], err = strconv.ParseUint(text, 0, 64); err != nil {
			m.t.Fatal(err)
		}
	}
	return banner
}

func (m *maker) of(name string) uint64 {
	v, ok := m.numbers[name]
	if !ok {
		m.t.Fatal("no number for " + name)
	}
	return v
}

// page gives the address of pages nothing is in yet.
func (m *maker) page(n uint64) uint64 {
	at := m.next * pageSize
	m.next += n
	return at
}

func (m *maker) u64(at, value uint64)                 { le.PutUint64(m.memory[at:], value) }
func (m *maker) set(at uint64, name string, v uint64) { m.u64(at+m.of(name), v) }

// entry puts an entry for a virtual address into page tables, at the level where one is for so many bits.
func (m *maker) entry(table, virtual uint64, bits int, value uint64) {
	for shift := 39; shift > bits; shift -= 9 {
		at := table + (virtual>>shift&511)*8
		if le.Uint64(m.memory[at:]) == 0 {
			m.u64(at, m.page(1)|present)
		}
		table = le.Uint64(m.memory[at:]) &^ (pageSize - 1)
	}
	m.u64(table+(virtual>>bits&511)*8, value)
}

// image maps pages for something in the kernel's own image, and gives the physical address of it.
func (m *maker) image(symbol string, n uint64) uint64 {
	at, to := m.of(symbol), m.page(n)
	for i := range n {
		m.entry(m.root, at&^(pageSize-1)+i*pageSize, 12, to+i*pageSize|present)
	}
	return to + at%pageSize
}

// Find gives the place of the superblock's page in a copy of the memory, or -1.
func (m *Machine) Find(in []byte) int { return bytes.Index(in, m.Memory[m.Super*pageSize:][:pageSize]) }
