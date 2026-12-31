package guest

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
)

// Process is one program that was running when the point was captured.
type Process struct {
	PID, Parent int // as programs in the machine see them
	KernelPID   int // as the kernel numbers it; not the same inside a PID namespace
	Name        string
	Command     []string
	Program     string // the file it runs, with " (deleted)" when that has no name left
	UID         uint32
	Started     uint64 // nanoseconds after the machine booted
	Files       []File
	Sockets     []Socket
	Kernel      bool // a thread of the kernel itself
	Exited      bool // ended, and waiting for its parent to notice

	mm       uint64
	sections map[string]uint64
}

// Key tells a process from a later one with the same number.
func (p *Process) Key() string { return fmt.Sprintf("%d@%d", p.KernelPID, p.Started) }

// File is an open file of a process.
type File struct {
	Descriptor int
	Path       string
	Deleted    bool
	inode      uint64
}

// Socket is an open socket of a process.
type Socket struct {
	Descriptor          int
	Family, Type, State string
	Local, Remote       string
	Unread              int // buffers that arrived and were not read
}

// Mapping is one page in the address space of a process.
type Mapping struct {
	Process           *Process
	Address           uint64
	Writable, Execute bool
	Untouched         bool // it may use the page, and has not yet
}

type mapped struct {
	page    uint32
	process uint16
	flags   uint8
	number  uint64
}

// Kernel is a guest kernel found in the memory of a point.
type Kernel struct {
	Build     string // which entry of kernels/ it is
	Processes []*Process

	memory
	layout  *layout
	slide   uint64 // how far the kernel is from where it was linked
	vmemmap uint64

	maps    []mapped            // every page some process has, in the order of pages
	tables  map[uint32]*Process // pages of page tables
	stacks  map[uint32]*Process // kernel stacks
	pipes   map[uint64][]*Process
	holders map[uint64][]*Process // who has an inode open
	mounts  map[uint64]string     // where a filesystem is mounted, by its superblock
	spaces  map[uint64]bool       // mount namespaces already read
	spaceOf map[uint64]*Process   // by its mm

	image, descriptors map[uint32]bool // pages of the kernel's own code and data, and of its array of pages
}

// whole gives how much of the memory is there from its first byte on without a gap. No region is empty, and no two have
// the same place: it could not be said which of them has the bytes.
func whole(regions []Region) (uint64, error) {
	var held, reached uint64
	for _, r := range slices.SortedFunc(slices.Values(regions), func(a, b Region) int { return cmp.Compare(a.At, b.At) }) {
		if r.Size == 0 || r.At+r.Size < r.At {
			return 0, fmt.Errorf("%w: a memory region at %d has %d bytes", ErrDamaged, r.At, r.Size)
		}
		if r.At < reached {
			return 0, fmt.Errorf("%w: two of its memory regions overlap at %d", ErrDamaged, r.At)
		}
		reached = r.At + r.Size
		if r.At == held {
			held = reached
		}
	}
	return held, nil
}

// Whole says if a point is all there: ErrDamaged or ErrIncomplete if it is not, and ErrUnknown if nobody can tell or no
// kernel runs in it. It reads none of the memory.
func Whole(regions []Region, state []byte) error {
	_, err := wholeMachine(regions, state)
	return err
}

func wholeMachine(regions []Region, state []byte) (*machine, error) {
	held, err := whole(regions)
	if err != nil {
		return nil, err
	}
	of, err := machineOf(state)
	if of != nil && held < of.memory { // that no kernel runs is no reason to let this pass
		return nil, fmt.Errorf("%w: %d bytes from the first on, of %d", ErrIncomplete, held, of.memory)
	}
	return of, err
}

// Open finds the kernel in a point's memory. It answers ErrUnknown unless the kernel there prints, byte for byte, the
// line one of the known builds prints. ErrDamaged and ErrIncomplete mean that the point is not whole: nothing is said about
// its kernel then.
func Open(regions []Region, state []byte) (*Kernel, error) {
	of, err := wholeMachine(regions, state)
	if err != nil {
		return nil, err
	}
	known, err := layouts()
	if err != nil {
		return nil, err
	}
	where := stretches(of.memory, of.growth)
	for _, l := range known {
		for _, cpu := range of.processors {
			// With page table isolation, a processor in user mode has a table without the kernel. The kernel's is
			// the page before it.
			for _, root := range []uint64{cpu.cr3 & address, cpu.cr3 & address &^ pageSize} {
				k := &Kernel{Build: l.name, layout: l, memory: memory{regions: regions, stretches: where, pages: map[uint64][]byte{}, root: root}}
				k.slide = cpu.lstar - l.symbol("entry_SYSCALL_64")
				found := string(k.read(l.symbol("linux_banner")+k.slide, len(l.banner)+1)) == l.banner+"\n"
				if found {
					err = k.walk()
				}
				// A page that cannot be read reads as zeros, and so looks like another kernel. It is not one.
				if k.failed != nil {
					return nil, k.failed
				}
				if err != nil {
					return nil, err
				}
				if found {
					return k, nil
				}
			}
		}
	}
	return nil, ErrUnknown
}

func (k *Kernel) field(at uint64, name string) uint64 { return at + k.layout.of(name) }
func (k *Kernel) pointer(at uint64, name string) uint64 {
	return k.u64(k.field(at, name))
}

const maxProcesses = 1 << 15

func (k *Kernel) walk() error {
	k.vmemmap = k.u64(k.layout.symbol("vmemmap_base") + k.slide)
	k.tables, k.stacks = map[uint32]*Process{}, map[uint32]*Process{}
	k.image, k.descriptors = map[uint32]bool{}, map[uint32]bool{}
	k.pipes, k.holders, k.mounts = map[uint64][]*Process{}, map[uint64][]*Process{}, map[uint64]string{}
	k.spaces, k.spaceOf = map[uint64]bool{}, map[uint64]*Process{}

	first := k.layout.symbol("init_task") + k.slide
	idle := &Process{Name: "idle", Kernel: true, sections: map[string]uint64{}}
	k.stack(k.pointer(first, "task_struct.stack"), idle)
	var tasks []uint64
	for task := first; ; {
		next := k.pointer(task, "task_struct.tasks")
		if next == 0 {
			return fmt.Errorf("%w: its list of processes is broken", ErrUnknown)
		}
		if task = next - k.layout.of("task_struct.tasks"); task == first {
			break
		}
		if len(k.Processes) == maxProcesses {
			return fmt.Errorf("%w: its list of processes has no end", ErrUnknown)
		}
		k.Processes = append(k.Processes, k.process(task))
		tasks = append(tasks, task)
	}
	// The last programs to start are the furthest in, so their view of the filesystems is the machine's own.
	for i := len(tasks) - 1; i >= 0; i-- {
		if at := k.pointer(tasks[i], "task_struct.nsproxy"); at != 0 && k.Processes[i].mm != 0 {
			k.table(k.pointer(at, "nsproxy.mnt_ns"))
		}
	}
	seen := map[uint64]int{}
	for i, p := range k.Processes {
		if p.mm == 0 {
			continue
		}
		if _, ok := seen[p.mm]; ok { // vfork: two processes in one address space
			continue
		}
		seen[p.mm], k.spaceOf[p.mm] = i, p
		k.space(p, uint16(i))
	}
	sort.Slice(k.maps, func(i, j int) bool {
		a, b := k.maps[i], k.maps[j]
		if a.page != b.page {
			return a.page < b.page
		}
		if a.process != b.process {
			return a.process < b.process
		}
		return a.number < b.number
	})
	k.itself()
	return nil
}

func (k *Kernel) process(task uint64) *Process {
	p := &Process{
		PID:       k.number(task),
		Parent:    k.number(k.pointer(task, "task_struct.real_parent")),
		KernelPID: int(int32(k.u32(k.field(task, "task_struct.pid")))),
		Name:      k.text(k.field(task, "task_struct.comm"), 16),
		UID:       k.u32(k.field(k.pointer(task, "task_struct.cred"), "cred.uid")),
		Started:   k.pointer(task, "task_struct.start_boottime"),
		mm:        k.pointer(task, "task_struct.mm"),
		Exited:    k.u32(k.field(task, "task_struct.exit_state")) != 0,
	}
	const kernelThread = 0x00200000 // PF_KTHREAD
	p.Kernel = k.u32(k.field(task, "task_struct.flags"))&kernelThread != 0

	// Every thread has a stack in the kernel.
	head := k.field(k.pointer(task, "task_struct.signal"), "signal_struct.thread_head")
	k.stack(k.pointer(task, "task_struct.stack"), p)
	for at, n := k.u64(head), 0; at != head && at != 0 && n < maxProcesses; at, n = k.u64(at), n+1 {
		k.stack(k.pointer(at-k.layout.of("task_struct.thread_node"), "task_struct.stack"), p)
	}
	if p.mm == 0 {
		return p
	}
	p.sections = map[string]uint64{}
	for _, name := range []string{"start_brk", "brk", "start_stack", "arg_start", "arg_end", "env_start", "env_end", "start_data", "end_data", "start_code", "end_code"} {
		p.sections[name] = k.pointer(p.mm, "mm_struct."+name)
	}
	if n := p.sections["arg_end"] - p.sections["arg_start"]; n > 0 && n < 1<<17 {
		k.in(p, func() {
			p.Command = strings.Split(strings.TrimRight(string(k.read(p.sections["arg_start"], int(min(n, 4096)))), "\x00"), "\x00")
		})
	}
	if exe := k.pointer(p.mm, "mm_struct.exe_file"); exe != 0 {
		p.Program = k.opened(exe).name()
	}
	k.files(task, p)
	return p
}

// number gives a process's number in the innermost PID namespace it is in, the one its own getpid answers.
func (k *Kernel) number(task uint64) int {
	pid := k.pointer(task, "task_struct.thread_pid")
	if pid == 0 {
		return 0
	}
	level := uint64(k.u32(k.field(pid, "pid.level")))
	return int(int32(k.u32(k.field(k.field(pid, "pid.numbers")+min(level, 32)*k.layout.of("sizeof_upid"), "upid.nr"))))
}

// in runs a function with the address space of a process instead of the kernel's.
func (k *Kernel) in(p *Process, do func()) {
	kernel := k.root
	if at, ok := k.physical(k.pointer(p.mm, "mm_struct.pgd")); ok {
		k.root = at
		do()
	}
	k.root = kernel
}

func (k *Kernel) stack(at uint64, p *Process) {
	if at == 0 {
		return
	}
	for i := uint64(0); i < k.layout.of("THREAD_SIZE"); i += pageSize {
		if x, ok := k.physical(at + i); ok {
			k.stacks[uint32(x/pageSize)] = p
		}
	}
}

// space walks the lower half of a process's page tables: every page it has, and the pages of the tables themselves.
func (k *Kernel) space(p *Process, number uint16) {
	root, ok := k.physical(k.pointer(p.mm, "mm_struct.pgd"))
	if !ok {
		return
	}
	k.tables[uint32(root/pageSize)] = p
	var level func(table, base uint64, shift, entries int)
	level = func(table, base uint64, shift, entries int) {
		b := k.page(table / pageSize)
		for i := range entries {
			e := le.Uint64(b[i*8:])
			if e&present == 0 {
				continue
			}
			at := base | uint64(i)<<shift
			if shift > 12 && e&large == 0 {
				k.tables[uint32(e&address/pageSize)] = p
				level(e&address, at, shift-9, 512)
				continue
			}
			var flags uint8
			if e&writable != 0 {
				flags |= 1
			}
			if e&noExec == 0 {
				flags |= 2
			}
			for j := uint64(0); j < 1<<(shift-12); j++ {
				k.maps = append(k.maps, mapped{uint32(e&address&^(1<<shift-1)/pageSize + j), number, flags, at/pageSize + j})
			}
		}
	}
	level(root, 0, 39, 256)
}

// Mapped gives who had a page of physical memory in their address space.
func (k *Kernel) Mapped(page uint64) []Mapping {
	i := sort.Search(len(k.maps), func(i int) bool { return uint64(k.maps[i].page) >= page })
	var out []Mapping
	for ; i < len(k.maps) && uint64(k.maps[i].page) == page; i++ {
		m := k.maps[i]
		out = append(out, Mapping{Process: k.Processes[m.process], Address: m.number * pageSize, Writable: m.flags&1 != 0, Execute: m.flags&2 != 0})
	}
	return out
}

// EachMapping calls do for every page of every process.
func (k *Kernel) EachMapping(do func(p *Process, address, page uint64)) {
	for _, m := range k.maps {
		do(k.Processes[m.process], m.number*pageSize, uint64(m.page))
	}
}

// itself notes the pages of the kernel's own code and data, and of its array of page descriptors.
func (k *Kernel) itself() {
	for at := k.layout.symbol("_text"); at < k.layout.symbol("_end"); at += pageSize {
		if x, ok := k.physical(at + k.slide); ok {
			k.image[uint32(x/pageSize)] = true
		}
	}
	size := k.layout.of("sizeof_page")
	for _, s := range k.stretches {
		first, last := k.vmemmap+s.at/pageSize*size, k.vmemmap+(s.at+s.size)/pageSize*size
		for at := first &^ (pageSize - 1); at < last; at += pageSize {
			if x, ok := k.physical(at); ok {
				k.descriptors[uint32(x/pageSize)] = true
			}
		}
	}
}

// ---- files ----

type opened struct {
	path    string
	deleted bool
	inode   uint64
}

func (o opened) name() string {
	if o.deleted {
		return o.path + " (deleted)"
	}
	return o.path
}

func (k *Kernel) opened(file uint64) opened {
	inode := k.pointer(file, "file.f_inode")
	at := k.field(file, "file.f_path")
	name, deleted := k.place(at), false
	if inode != 0 {
		deleted = k.u32(k.field(inode, "inode.i_nlink")) == 0
	}
	return opened{name, deleted, inode}
}

// place gives the full path of a struct path, the way the kernel does: up to the root of a mount, then on from the
// directory it is mounted on.
func (k *Kernel) place(at uint64) string {
	return k.from(k.pointer(at, "path.dentry"), k.pointer(at, "path.mnt"))
}

func (k *Kernel) from(entry, mnt uint64) string {
	if entry == 0 {
		return ""
	}
	var parts []string
	for range 512 {
		if mnt != 0 && entry == k.pointer(mnt, "vfsmount.mnt_root") {
			mount := mnt - k.layout.of("mount.mnt")
			up := k.pointer(mount, "mount.mnt_parent")
			if up == mount || up == 0 {
				break
			}
			entry, mnt = k.pointer(mount, "mount.mnt_mountpoint"), k.field(up, "mount.mnt")
			continue
		}
		up := k.pointer(entry, "dentry.d_parent")
		if up == entry || up == 0 {
			break
		}
		parts = append(parts, k.text(k.pointer(entry, "dentry.d_name.name"), 256))
		entry = up
	}
	if len(parts) == 0 {
		// The root of everything, or a file that never had a directory, such as a memfd or a pipe.
		if name := k.text(k.pointer(entry, "dentry.d_name.name"), 256); name != "/" {
			return name
		}
	}
	slices.Reverse(parts)
	return "/" + strings.Join(parts, "/")
}

// table reads a mount namespace: where each filesystem is mounted whole. Namespaces read first win.
func (k *Kernel) table(space uint64) {
	if space == 0 || k.spaces[space] {
		return
	}
	k.spaces[space] = true
	k.tree(k.pointer(space, "mnt_namespace.mounts"), func(node uint64) {
		mount := node - k.layout.of("mount.mnt_node")
		mnt := k.field(mount, "mount.mnt")
		super, root := k.pointer(mnt, "vfsmount.mnt_sb"), k.pointer(mnt, "vfsmount.mnt_root")
		if k.pointer(root, "dentry.d_parent") != root { // only part of the filesystem is here
			return
		}
		if _, ok := k.mounts[super]; !ok {
			k.mounts[super] = k.from(root, mnt)
		}
	})
}

// tree visits the nodes of one of the kernel's red-black trees.
func (k *Kernel) tree(root uint64, do func(node uint64)) {
	left := 1 << 16
	var visit func(uint64)
	visit = func(node uint64) {
		if left--; node == 0 || left < 0 {
			return
		}
		visit(k.pointer(node, "rb_node.rb_left"))
		do(node)
		visit(k.pointer(node, "rb_node.rb_right"))
	}
	visit(root)
}

func (k *Kernel) files(task uint64, p *Process) {
	table := k.pointer(task, "task_struct.files")
	if table == 0 {
		return
	}
	table = k.pointer(table, "files_struct.fdt")
	count, list := k.u32(k.field(table, "fdtable.max_fds")), k.pointer(table, "fdtable.fd")
	for i := range min(count, 1<<16) {
		at := k.u64(list + uint64(i)*8)
		if at == 0 {
			continue
		}
		o := k.opened(at)
		if o.inode == 0 {
			continue
		}
		k.holders[o.inode] = append(k.holders[o.inode], p)
		switch k.u16(k.field(o.inode, "inode.i_mode")) & 0xF000 {
		case 0x1000:
			k.pipe(o.inode, p)
			continue
		case 0xC000:
			p.Sockets = append(p.Sockets, k.socket(o.inode, int(i)))
			continue
		}
		p.Files = append(p.Files, File{int(i), o.path, o.deleted, o.inode})
	}
}

func (k *Kernel) pipe(inode uint64, p *Process) {
	pipe := k.pointer(inode, "inode.i_pipe")
	if pipe == 0 {
		return
	}
	size, list := k.u32(k.field(pipe, "pipe_inode_info.ring_size")), k.pointer(pipe, "pipe_inode_info.bufs")
	for i := range min(size, 1<<12) {
		if page := k.pointer(list+uint64(i)*k.layout.of("sizeof_pipe_buffer"), "pipe_buffer.page"); page != 0 && !slices.Contains(k.pipes[page], p) {
			k.pipes[page] = append(k.pipes[page], p)
		}
	}
}

// ---- pages ----

// Kind says what a page of memory was.
type Kind string

// The kinds of page.
const (
	KindProcess Kind = "process"      // in the address space of a process
	KindFile    Kind = "file"         // a file's contents, kept in memory
	KindTable   Kind = "page tables"  // of a process
	KindStack   Kind = "kernel stack" // of a process or of the kernel
	KindSlab    Kind = "kernel objects"
	KindPipe    Kind = "pipe"
	KindLeft    Kind = "process memory, let go" // its process ended or unmapped it, and the kernel has not taken it back
	KindFree    Kind = "free"
	KindOwn     Kind = "kernel image"
	KindBuffer  Kind = "disk buffers" // blocks of a disk read or written past its filesystem's files
	KindKernel  Kind = "kernel other"
)

// Page says what one page of physical memory was at the moment of the capture.
type Page struct {
	Kind     Kind
	Mappings []Mapping
	File     *Cached // for a page of a file, mapped or not
	Process  *Process
	Name     string // of the kernel's cache of objects, or of its part
}

// Cached is a page of a file in memory.
type Cached struct {
	Path       string // from the root of the machine if Placed, or else of its filesystem; empty if the kernel has forgotten it
	Placed     bool
	Filesystem string
	Device     string // such as vda, for a filesystem on a disk
	Block      uint64 // which 4 KiB of the file
	Deleted    bool
	Dirty      bool // newer than the disk

	// The file itself, to find it on its disk by.
	Number uint64
	Size   uint64
	Links  uint32
	Mode   uint16

	inode uint64
	super uint64
	space uint64
}

// Had reports whether this kernel already had a file in memory that a kernel of a later point has. A file stays in its
// place for as long as it is in memory. So it is the same one if that place has the same number and the same filesystem.
// If in doubt it is taken for the same: the place of a file that was removed keeps both until something else is there.
func (k *Kernel) Had(c *Cached) bool {
	return k.pointer(c.inode, "inode.i_ino") == c.Number && k.pointer(c.inode, "inode.i_sb") == c.super
}

// What says what a page was.
func (k *Kernel) What(number uint64) Page {
	at := k.vmemmap + number*k.layout.of("sizeof_page")
	head := at
	if x := k.pointer(at, "page.compound_head"); x&1 != 0 {
		head = x - 1
	}
	kind := uint64(k.u32(k.field(head, "page.page_type")) >> 24)
	page := Page{Kind: KindKernel, Mappings: k.Mapped(number)}
	switch kind {
	case k.layout.of("PGTY_slab"):
		page.Kind, page.Name = KindSlab, k.text(k.pointer(k.pointer(head, "slab.slab_cache"), "kmem_cache.name"), 64)
		return page
	case k.layout.of("PGTY_buddy"):
		page.Kind = KindFree
		return page
	case k.layout.of("PGTY_table"):
		page.Kind, page.Process = KindTable, k.tables[uint32(number)]
		return page
	}
	page.File = k.cached(head, (at-head)/k.layout.of("sizeof_page"))
	switch {
	case page.File != nil && page.File.Filesystem == "bdev":
		page.Kind, page.Name = KindBuffer, page.File.Device
	case page.File != nil:
		page.Kind = KindFile
		page.Mappings = k.sharers(page.File, page.Mappings)
	case k.image[uint32(number)] && k.pointer(head, "page.flags")&(1<<k.layout.of("PG_reserved")) != 0:
		// Every process has some of these in its address space, such as the clock the kernel keeps for all of them. A
		// page of the image that is not reserved was only needed to boot, and has been something else since.
		page.Kind, page.Name = KindOwn, "kernel image"
	case len(page.Mappings) > 0:
		page.Kind = KindProcess
	case k.stacks[uint32(number)] != nil:
		page.Kind, page.Process = KindStack, k.stacks[uint32(number)]
	case k.tables[uint32(number)] != nil:
		page.Kind, page.Process = KindTable, k.tables[uint32(number)]
	case k.pipes[at] != nil:
		page.Kind, page.Process = KindPipe, k.pipes[at][0]
	case k.descriptors[uint32(number)]:
		page.Kind, page.Name = KindOwn, "page descriptors"
	case k.u32(k.field(head, "page._refcount")) == 0:
		page.Kind = KindFree
	case k.pointer(head, "page.mapping")&3 == 1: // it says it is a process's, and no process has it
		page.Kind = KindLeft
	}
	return page
}

// sharers adds the processes that have a file's page in their address space and have not touched it yet, so that their
// page tables don't show it. The file itself lists every address space it is in.
func (k *Kernel) sharers(c *Cached, have []Mapping) []Mapping {
	k.tree(k.pointer(c.space, "address_space.i_mmap"), func(node uint64) {
		area := node - k.layout.of("vm_area_struct.shared.rb")
		p := k.spaceOf[k.pointer(area, "vm_area_struct.vm_mm")]
		first, start := k.pointer(area, "vm_area_struct.vm_pgoff"), k.pointer(area, "vm_area_struct.vm_start")
		at := start + (c.Block-first)*pageSize
		if p == nil || c.Block < first || at >= k.pointer(area, "vm_area_struct.vm_end") {
			return
		}
		for _, m := range have {
			if m.Process == p && m.Address == at {
				return
			}
		}
		have = append(have, Mapping{Process: p, Address: at, Untouched: true})
	})
	return have
}

func (k *Kernel) cached(head, inside uint64) *Cached {
	space := k.pointer(head, "page.mapping")
	if space == 0 || space&3 != 0 { // memory of a process, or of a driver
		return nil
	}
	inode := k.pointer(space, "address_space.host")
	if inode == 0 {
		return nil
	}
	super := k.pointer(inode, "inode.i_sb")
	c := &Cached{
		Filesystem: k.text(k.pointer(k.pointer(super, "super_block.s_type"), "file_system_type.name"), 32),
		Device:     k.text(k.field(super, "super_block.s_id"), 32),
		Block:      k.pointer(head, "page.__folio_index") + inside,
		Deleted:    k.u32(k.field(inode, "inode.i_nlink")) == 0,
		Dirty:      k.pointer(head, "page.flags")&(1<<k.layout.of("PG_dirty")|1<<k.layout.of("PG_writeback")) != 0,
		Number:     k.pointer(inode, "inode.i_ino"),
		Size:       k.pointer(inode, "inode.i_size"),
		Links:      k.u32(k.field(inode, "inode.i_nlink")),
		Mode:       uint16(k.u32(k.field(inode, "inode.i_mode"))),
		inode:      inode,
		super:      super,
		space:      space,
	}
	if c.Filesystem == "" {
		return nil
	}
	if alias := k.pointer(inode, "inode.i_dentry"); alias != 0 {
		c.Path = k.from(alias-k.layout.of("dentry.d_u.d_alias"), 0)
		if where, ok := k.mounts[super]; ok && strings.HasPrefix(c.Path, "/") {
			c.Path, c.Placed = path.Join(where, c.Path), true
		}
	}
	return c
}

// Mounts gives the directory each disk is mounted on, by the kernel's name of the disk.
func (k *Kernel) Mounts() map[string]string {
	out := map[string]string{}
	for super, where := range k.mounts {
		if name := k.text(k.field(super, "super_block.s_id"), 32); name != "" {
			out[name] = where
		}
	}
	return out
}

// Failed gives the first failure to read the guest's memory. Everything said after it is worthless.
func (k *Kernel) Failed() error { return k.failed }

// Holders gives the processes that have a cached file open.
func (k *Kernel) Holders(c *Cached) []*Process { return k.holders[c.inode] }

// Section says which part of a process an address is in.
func (p *Process) Section(at uint64) string {
	in := func(from, to string) bool { return at >= p.sections[from]&^(pageSize-1) && at < p.sections[to] }
	switch s := p.sections["start_stack"]; {
	case in("start_brk", "brk"):
		return "heap"
	case at < s+(1<<20) && at+(8<<20) >= s:
		return "stack"
	case in("start_data", "end_data"):
		return "data"
	}
	return "anonymous"
}
