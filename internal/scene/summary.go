package scene

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/aoyamari/warmscene/internal/ext4"
	"github.com/aoyamari/warmscene/internal/guest"
)

// Row is one line of the answer: everything that changed for one process, one file, or one part of the kernel.
type Row struct {
	Kind   string `json:"kind"` // process, gone, file, kernel
	Name   string `json:"name"`
	Status string `json:"status,omitempty"` // new, ended, running; new, removed, changed, renamed, read
	Pages  int    `json:"pages"`
	Blocks int    `json:"blocks,omitempty"`

	PID        int            `json:"pid,omitempty"`
	Parent     int            `json:"parent,omitempty"`
	Command    []string       `json:"command,omitempty"`
	Program    string         `json:"program,omitempty"`
	Sections   map[string]int `json:"sections,omitempty"`
	Executable int            `json:"executable,omitempty"` // changed pages that hold code and belong to no file
	Sockets    []string       `json:"sockets,omitempty"`    // that it did not have before

	Before map[string]int `json:"before,omitempty"` // of pages nobody has now: who had them at the older point
	Left   *Left          `json:"left,omitempty"`   // of a process that ended

	Paths      []string `json:"paths,omitempty"`
	Disk       string   `json:"disk,omitempty"`
	OnlyMemory bool     `json:"onlyInMemory,omitempty"` // the later point's disk has no such file, or there is no disk for it
	Holders    []string `json:"holders,omitempty"`      // who has it open

	Usual      int  `json:"usual,omitempty"` // how many of its pages changed in the quiet pair
	Background bool `json:"background"`

	key string
}

// Key is the same for the same process, file or part of the kernel in every summary of one machine.
func (r *Row) Key() string { return r.key }

// Summary is a diff that a person can read. Every changed page and block is counted in exactly one row.
type Summary struct {
	Rows   []*Row `json:"rows"`
	Pages  int    `json:"pages"`
	Blocks int    `json:"blocks"`

	PageRows  []*Row   `json:"-"` // the row of each page of the diff
	BlockRows [][]*Row `json:"-"` // of each block of each disk
}

// Quiet is what changed in a pair of points between which nothing was done.
type Quiet map[string]int

// QuietOf makes the baseline from the diff of a quiet pair.
func QuietOf(d *Diff) Quiet {
	q := Quiet{}
	for _, r := range Summarize(d, nil).Rows {
		q[r.key] += r.Pages + r.Blocks
	}
	return q
}

type summary struct {
	*Diff
	rows map[string]*Row
}

func (s *summary) row(key string, fill func(*Row)) *Row {
	r := s.rows[key]
	if r == nil {
		r = &Row{key: key}
		fill(r)
		s.rows[key] = r
	}
	return r
}

// Summarize groups a diff by who the changes belong to. With a baseline, rows that changed no more than they do when
// nothing happens are marked as background. They are never left out.
func Summarize(d *Diff, quiet Quiet) *Summary {
	s := &summary{d, map[string]*Row{}}
	files := s.files()
	out := &Summary{Pages: len(d.Pages)}
	for _, p := range d.Pages {
		r := s.page(p, files)
		r.Pages++
		out.PageRows = append(out.PageRows, r)
	}
	for _, dd := range d.Disks {
		out.Blocks += len(dd.Blocks)
		var rows []*Row
		for _, b := range dd.Blocks {
			r := s.block(dd, b, files)
			r.Blocks++
			rows = append(rows, r)
		}
		out.BlockRows = append(out.BlockRows, rows)
	}
	s.processes()

	for _, r := range s.rows {
		r.Usual = quiet[r.key]
		n := r.Pages + r.Blocks
		switch {
		case r.Kind == "kernel", r.Status == "read":
			r.Background = true
		case r.Kind == "process" && r.Status == "running":
			// A socket that was not there before is news, however little memory it took.
			r.Background = len(r.Sockets) == 0 && (n == 0 || (quiet != nil && r.Usual > 0 && n <= max(2*r.Usual, r.Usual+8)))
		case r.Kind == "file" && r.Status == "changed", r.Kind == "gone":
			r.Background = quiet != nil && r.Usual > 0 && n <= max(2*r.Usual, r.Usual+8)
		}
		out.Rows = append(out.Rows, r)
	}
	rank := func(r *Row) int {
		order := map[string]int{"process new": 0, "process ended": 1, "file new": 2, "file removed": 3, "file renamed": 4, "process running": 5, "file changed": 6, "gone ": 7}
		n, ok := order[r.Kind+" "+r.Status]
		if !ok {
			n = 9
		}
		if r.Background {
			n += 10
		}
		return n
	}
	slices.SortFunc(out.Rows, func(a, b *Row) int {
		return cmp.Or(rank(a)-rank(b), (b.Pages+b.Blocks)-(a.Pages+a.Blocks), strings.Compare(a.Name, b.Name))
	})
	return out
}

// fileID names a file across two points: its disk, inode and generation, since numbers are used again.
type fileID struct {
	disk              int
	inode, generation uint32
}

type fileState struct{ before, after *ext4.Inode }

type files struct {
	byID   map[fileID]*fileState
	byPath []map[string]fileID // one map a disk, for the point after
	before []map[string]bool   // the same for the point before, or nothing if its filesystem could not be read
	blocks map[fileID]int      // changed blocks of its contents
}

// files lines up the files of the two points. If only the filesystem of the later one could be read, the files are
// there and their states before are not, and nothing is known of files that came or went.
func (s *summary) files() *files {
	f := &files{byID: map[fileID]*fileState{}, blocks: map[fileID]int{}}
	for i, dd := range s.Disks {
		paths := map[string]fileID{}
		f.byPath, f.before = append(f.byPath, paths), append(f.before, nil)
		if dd.before.FS != nil {
			f.before[i] = map[string]bool{}
			for _, n := range dd.before.FS.Files() {
				for _, p := range n.Paths {
					f.before[i][at(dd.before.Mount, p)] = true
				}
			}
		}
		if dd.after.FS == nil {
			continue
		}
		if dd.before.FS != nil {
			for number, n := range dd.before.FS.Files() {
				f.byID[fileID{i, number, n.Generation}] = &fileState{before: n}
			}
		}
		for number, n := range dd.after.FS.Files() {
			id := fileID{i, number, n.Generation}
			st := f.byID[id]
			if st == nil {
				st = &fileState{}
				f.byID[id] = st
			}
			st.after = n
			for _, p := range n.Paths {
				paths[at(dd.Mount, p)] = id
			}
		}
		for _, b := range dd.Blocks {
			for _, o := range b.Now {
				if o.Inode != nil && o.Kind == ext4.KindData {
					f.blocks[fileID{i, o.Inode.Number, o.Inode.Generation}]++
				}
			}
		}
		if dd.before.FS == nil {
			continue
		}
		// Files that came or went, or lost or got a name, have a row even if no block of their contents changed.
		for id, st := range f.byID {
			if id.disk != i || id.inode < 11 {
				continue
			}
			if st.before == nil || st.after == nil || !slices.Equal(st.before.Paths, st.after.Paths) {
				s.fileRow(id, st)
			}
		}
	}
	return f
}

func (s *summary) fileRow(id fileID, st *fileState) *Row {
	return s.row(fmt.Sprintf("file %d/%d/%d", id.disk, id.inode, id.generation), func(r *Row) {
		dd, n := s.Disks[id.disk], st.after
		r.Kind, r.Disk, r.Status = "file", dd.Name, "changed"
		switch {
		case dd.before.FS == nil: // it may be new, and nobody can tell
		case st.before == nil:
			// It was not on the disk. It can have been in memory, and not written yet: that is for the kernels to say.
			if s.A.Kernel != nil && s.B.Kernel != nil {
				r.Status = "new"
			}
		case st.after == nil:
			r.Status, n = "removed", st.before
		case !slices.Equal(st.before.Paths, st.after.Paths):
			r.Status = "renamed"
			if len(st.after.Paths) == 0 {
				r.Status = "removed" // but still open
			}
		}
		for _, p := range n.Paths {
			r.Paths = append(r.Paths, at(dd.Mount, p))
		}
		if len(r.Paths) == 0 && st.before != nil {
			for _, p := range st.before.Paths {
				r.Paths = append(r.Paths, at(dd.Mount, p))
			}
		}
		r.Name = strings.Join(r.Paths, " = ")
		if r.Status == "renamed" && len(st.before.Paths) > 0 {
			var old []string
			for _, p := range st.before.Paths {
				old = append(old, at(dd.Mount, p))
			}
			r.Name = strings.Join(old, " = ") + " -> " + r.Name
		}
		if r.Name == "" {
			r.Name = fmt.Sprintf("%s: inode %d, which has no name", dd.Name, id.inode)
		}
		if n.Directory() {
			r.Name += "/"
		}
	})
}

func (s *summary) kernelRow(name string) *Row {
	return s.row("kernel "+name, func(r *Row) { r.Kind, r.Name = "kernel", name })
}

func (s *summary) processRow(p *guest.Process) *Row {
	return s.row("process "+p.Key(), func(r *Row) {
		r.Kind, r.Name, r.PID, r.Parent, r.Command, r.Program, r.Status = "process", p.Name, p.PID, p.Parent, p.Command, p.Program, "running"
		r.Sections = map[string]int{}
	})
}

// anonymous reports whether a cached page is shared memory that has no name anywhere.
func anonymous(c *guest.Cached) bool {
	return c.Filesystem == "tmpfs" && !strings.HasPrefix(c.Path, "/")
}

// page gives the row a changed page belongs in.
func (s *summary) page(p Page, f *files) *Row {
	now := p.Now
	var owner *guest.Process
	section := string(now.Kind)
	switch {
	case s.B.Kernel == nil:
		return s.kernelRow("memory of a kernel this program does not know")
	case now.Kind == guest.KindFile && !(anonymous(now.File) && len(now.Mappings) > 0):
		return s.cached(p, f)
	case now.Kind == guest.KindFile:
		owner, section = now.Mappings[0].Process, "shared memory"
	case now.Kind == guest.KindProcess:
		owner, section = now.Mappings[0].Process, now.Mappings[0].Process.Section(now.Mappings[0].Address)
	case now.Kind == guest.KindTable, now.Kind == guest.KindStack, now.Kind == guest.KindPipe:
		owner = now.Process
	}
	switch now.Kind {
	case guest.KindLeft:
		return s.gone("memory a process let go of, not free yet", p)
	case guest.KindFree:
		return s.gone("free memory that something wrote and gave back", p)
	}
	if owner == nil || owner.Kernel || owner.PID == 0 {
		name := string(now.Kind)
		if now.Kind == guest.KindOwn {
			name = now.Name
		}
		return s.kernelRow(name)
	}
	r := s.processRow(owner)
	r.Sections[section]++
	if now.Kind == guest.KindProcess && now.Mappings[0].Execute {
		r.Executable++
	}
	return r
}

// gone gives the row of a page that changed and that nobody has any more. A program that came and went between the two points
// leaves no other trace in memory than such pages.
func (s *summary) gone(name string, p Page) *Row {
	r := s.row("gone "+name, func(r *Row) { r.Kind, r.Name, r.Before = "gone", name, map[string]int{} })
	if len(p.Was.Mappings) > 0 && p.Was.File == nil {
		was := p.Was.Mappings[0].Process
		r.Before[fmt.Sprintf("%s/%d", was.Name, was.PID)]++
	}
	return r
}

// paths gives the one name a cached file goes by, or none.
func paths(c *guest.Cached) []string {
	if c.Path == "" {
		return nil
	}
	return []string{c.Path}
}

// inMemory are the filesystems that have no disk. All there is of their files is in memory, always.
var inMemory = map[string]bool{"tmpfs": true, "ramfs": true, "devtmpfs": true, "hugetlbfs": true}

// had reports whether the file a page is of now was in memory at the older point already. It says nothing if that point's
// kernel is not known.
func had(p Page) bool {
	return p.Had || p.Was.File != nil && p.Was.File.Path == p.Now.File.Path
}

// absent reports whether a file with a page in memory was not there at the older point, for certain. It was not in the
// memory of that moment, and not on its disk either: so both must be known, and a disk that has the name or the number
// for some file leaves it open.
func (s *summary) absent(p Page, f *files, disk int) bool {
	c := p.Now.File
	if s.A.Kernel == nil || had(p) {
		return false
	}
	if disk < 0 {
		return inMemory[c.Filesystem]
	}
	fs := s.Disks[disk].before.FS
	return fs != nil && !f.before[disk][c.Path] && fs.Files()[uint32(c.Number)] == nil
}

// cached gives the row of a page of a file. The file is new only if every page of it that changed says so.
func (s *summary) cached(p Page, f *files) *Row {
	c := p.Now.File
	name := c.Path
	if name == "" {
		name = "files whose names are not in memory any more"
	}
	for i := range s.Disks {
		if c.Device != device(i) {
			continue
		}
		id, ok := f.byPath[i][c.Path]
		st := f.byID[id]
		if ok && (c.Dirty || f.blocks[id] > 0 || (st.before == nil && s.Disks[i].before.FS != nil)) {
			r := s.fileRow(id, st)
			if r.Status == "new" && had(p) { // the older point had it, and had not written it to the disk yet
				r.Status = "changed"
			}
			return s.holders(r, c)
		}
		if !ok && c.Dirty { // written so lately that not even its name is on the disk, or nobody can read the disk
			r := s.row("cached "+c.Path, func(r *Row) {
				r.Kind, r.Name, r.Paths, r.Status, r.Disk, r.OnlyMemory = "file", name, paths(c), "new", s.Disks[i].Name, s.Disks[i].after.FS != nil
			})
			if !s.absent(p, f, i) {
				r.Status = "changed"
			}
			return s.holders(r, c)
		}
		return s.row("file read", func(r *Row) { r.Kind, r.Name, r.Status = "file", "files read from the disks", "read" })
	}
	r := s.row("cached "+c.Filesystem+" "+c.Path, func(r *Row) {
		r.Kind, r.Name, r.Paths, r.Status, r.OnlyMemory = "file", name, paths(c), "new", inMemory[c.Filesystem]
		if c.Deleted {
			r.Name += " (deleted)"
		}
	})
	if !s.absent(p, f, -1) {
		r.Status = "changed"
	}
	return s.holders(r, c)
}

// holders adds who has a file open to its row.
func (s *summary) holders(r *Row, c *guest.Cached) *Row {
	for _, p := range s.B.Kernel.Holders(c) {
		if name := fmt.Sprintf("%s/%d", p.Name, p.PID); !slices.Contains(r.Holders, name) {
			r.Holders = append(r.Holders, name)
		}
	}
	return r
}

// block gives the row a changed block belongs in.
func (s *summary) block(dd *DiskDiff, b Block, f *files) *Row {
	index := slices.Index(s.Disks, dd)
	if dd.after.FS == nil {
		return s.row("disk "+dd.Name, func(r *Row) {
			r.Kind, r.Name, r.Status, r.Disk = "file", "disk "+dd.Name+", which has no ext4 filesystem", "changed", dd.Name
		})
	}
	for _, o := range b.Now {
		if o.Inode != nil && o.Inode.Number >= 11 && (o.Kind == ext4.KindData || o.Kind == ext4.KindDirectory) {
			id := fileID{index, o.Inode.Number, o.Inode.Generation}
			return s.fileRow(id, f.byID[id])
		}
	}
	name := "filesystem bookkeeping"
	switch b.Now[0].Kind {
	case ext4.KindJournal:
		name = "filesystem journal"
	case ext4.KindFree:
		name = "blocks in no file"
	}
	return s.row("kernel "+dd.Name+" "+name, func(r *Row) { r.Kind, r.Name, r.Disk = "kernel", dd.Name+": "+name, dd.Name })
}

// processes adds the processes that came and went, and the sockets that are new.
func (s *summary) processes() {
	if s.A.Kernel == nil || s.B.Kernel == nil {
		return
	}
	before := map[string]*guest.Process{}
	for _, p := range s.A.Kernel.Processes {
		before[p.Key()] = p
	}
	for _, p := range s.B.Kernel.Processes {
		if p.Kernel {
			continue
		}
		old := before[p.Key()]
		had := map[string]bool{}
		if old != nil {
			for _, x := range old.Sockets {
				had[Describe(x)] = true
			}
		}
		var fresh []string
		for _, x := range p.Sockets {
			if text := Describe(x); !had[text] {
				fresh = append(fresh, text)
			}
		}
		if old != nil && len(fresh) == 0 && s.rows["process "+p.Key()] == nil {
			continue
		}
		r := s.processRow(p)
		r.Sockets = fresh
		if old == nil {
			r.Status = "new"
		}
	}
	for key, p := range s.ended() {
		r := s.processRow(p)
		r.Status, r.Left = "ended", s.Left[key]
	}
}

// Describe says what a socket is, on one line.
func Describe(x guest.Socket) string {
	out := strings.TrimSpace(x.Family + " " + x.Type)
	if x.Local != "" {
		out += " " + x.Local
	}
	if x.Remote != "" {
		out += " -> " + x.Remote
	}
	if x.State != "" {
		out += ", " + x.State
	}
	return out
}
