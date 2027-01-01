// Package verify checks sealed evidence. It is written from FORMAT.md alone and shares no code with the rest of
// Warmscene, so that a mistake in how evidence is written or read does not hide itself here. It needs no cluster, no
// pool, no network and no root.
package verify

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
)

const (
	format    = "warmscene-evidence/1"
	virtax    = "0.1.24" // the release whose points the format was made for
	pageBytes = 4096
	chunk     = 1 << 20
	zeros     = ^uint64(0)
	mostBytes = 1 << 60 // of a memory region or a disk; far more than there is, and two of them still add up
	mostSaid  = 20      // problems told one by one
)

type manifest struct {
	Format string `json:"format"`
	Virtax string
	Points []struct {
		Label, ID, State string
		Memory           []space
		Disks            []space
	}
	Changes []struct {
		From, To, File string
		Pages, Blocks  int
	}
	Files map[string]struct {
		Size   int64
		SHA256 string
	}
}

// space is a memory region or a disk.
type space struct {
	Name    string
	At      uint64
	Size    uint64
	Layers  []string
	Content string
}

type changes struct {
	From, To string
	Pages    []change
	Disks    []struct {
		Name   string
		Blocks []change
	}
}

type change struct {
	At            uint64
	Before, After string
}

// Report is what a check found.
type Report struct {
	Seal     string   // of the folder as it is
	Problems []string // none if the evidence is accepted
	Virtax   string   // the release the evidence is of, if it is one that is not supported: then nothing more was checked
	Points   int
	Files    int
	Bytes    int64
	Pages    int // changed pages of memory that were found again
	Blocks   int // changed blocks of disks that were found again
}

// Accepted reports whether the folder is the one that was sealed, and holds what it says.
func (r *Report) Accepted() bool { return len(r.Problems) == 0 && r.Virtax == "" }

func (r *Report) problem(format string, a ...any) {
	if len(r.Problems) == mostSaid {
		r.Problems = append(r.Problems, "and more")
	}
	if len(r.Problems) < mostSaid {
		r.Problems = append(r.Problems, fmt.Sprintf(format, a...))
	}
}

// Folder checks evidence against its seal, in four steps that each stand alone: the seal is of this manifest; the
// files are the ones the manifest lists, no more and no fewer; the layers put together give the content the manifest
// says each point has; and comparing the points page by page gives exactly the changes that were sealed.
func Folder(path, seal string) *Report {
	r := &Report{}
	if e := r.open(path, seal); e != nil {
		defer e.close()
		r.contents(e)
	}
	return r
}

// evidence is a folder in which every file is the one in the manifest, and is open.
type evidence struct {
	manifest
	files map[string]*file
}

func (e *evidence) close() {
	for _, f := range e.files {
		f.from.Close()
	}
}

// open takes the first two steps, and gives nothing if there is no use in the others. Every file is opened once, in the
// one folder there was at the start: a name or a link that leads out of it is an error.
func (r *Report) open(path, seal string) *evidence {
	root, err := os.OpenRoot(path)
	if err != nil {
		r.problem("the folder cannot be read: %v", err)
		return nil
	}
	defer root.Close()
	first, err := plainFile(root, "manifest.json")
	if err != nil {
		r.problem("the manifest cannot be read: %v", err)
		return nil
	}
	raw, err := io.ReadAll(first)
	first.Close()
	if err != nil {
		r.problem("the manifest cannot be read: %v", err)
		return nil
	}
	r.Seal = hash(raw)
	if !strings.EqualFold(strings.TrimSpace(seal), r.Seal) {
		r.problem("the seal is of another manifest")
	}
	e := &evidence{files: map[string]*file{}}
	if err := json.Unmarshal(raw, &e.manifest); err != nil {
		r.problem("the manifest cannot be read: %v", err)
		return nil
	}
	if e.Format != format {
		r.problem("the format is %q and not %q", e.Format, format)
		return nil
	}
	if e.Virtax != "" && e.Virtax != virtax {
		r.Virtax = e.Virtax
		return nil
	}
	if !r.inventory(root, e) || !r.hashes(e) || !r.shape(&e.manifest) {
		e.close()
		return nil
	}
	return e
}

func hash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// plainFile opens a file that is one: no link, no pipe, and not one that has another name somewhere else, through which
// it could be written to.
func plainFile(root *os.Root, name string) (*os.File, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0) // a pipe would wait for someone to write to it
	if err != nil {
		return nil, err
	}
	// Asked of the open file: what the name is of can be another file by now.
	is, err := f.Stat()
	if err == nil && is.Mode().IsRegular() {
		if s, ok := is.Sys().(*syscall.Stat_t); !ok || uint64(s.Nlink) > 1 {
			err = fmt.Errorf("%s is a hard link", name)
		}
	}
	var there fs.FileInfo
	if err == nil {
		there, err = root.Lstat(name)
	}
	if err == nil && !(is.Mode().IsRegular() && os.SameFile(is, there)) {
		err = fmt.Errorf("%s is not a plain file", name)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// inventory opens the files of the manifest, if they are the files of the folder and all of them are plain ones.
func (r *Report) inventory(root *os.Root, e *evidence) bool {
	good := true
	wrong := func(format string, a ...any) {
		good = false
		r.problem(format, a...)
	}
	found := map[string]bool{}
	err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir():
		case !d.Type().IsRegular():
			wrong("%s is not a plain file", name)
		case name != "manifest.json":
			found[name] = true
		}
		return nil
	})
	if err != nil {
		wrong("the folder cannot be read: %v", err)
	}
	for _, name := range slices.Sorted(maps.Keys(found)) {
		if _, ok := e.Files[name]; !ok {
			wrong("%s was not sealed", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(e.Files)) {
		if !found[name] {
			wrong("%s is missing", name)
			continue
		}
		f, err := plainFile(root, name)
		if err != nil {
			wrong("%v", err)
			continue
		}
		e.files[name] = &file{name: name, from: f}
	}
	return good
}

// hashes checks that the files are the ones that were sealed.
func (r *Report) hashes(e *evidence) bool {
	names := slices.Sorted(maps.Keys(e.Files))
	same := make([]bool, len(names))
	many(len(names), func(i int) {
		f, want := e.files[names[i]], e.Files[names[i]]
		sum, err := f.hash()
		same[i] = err == nil && f.size == uint64(want.Size) && sum == want.SHA256
	})
	for i, name := range names {
		if !same[i] {
			r.problem("%s was changed", name)
		}
		r.Files++
		r.Bytes += e.Files[name].Size
	}
	return !slices.Contains(same, false)
}

// file is a file of the folder. Checking a file and then using it are two things, and it can be written to in between.
// So the check leaves a hash of every page of the file, taken from the bytes that went into the hash of it all, and
// nothing is used that does not have the hash its page had then.
type file struct {
	name  string
	from  *os.File
	size  uint64
	pages [][sha256.Size]byte
}

func (f *file) hash() (string, error) {
	h, buffer := sha256.New(), make([]byte, chunk)
	for {
		n, err := io.ReadFull(f.from, buffer)
		h.Write(buffer[:n])
		for page := range slices.Chunk(buffer[:n], pageBytes) {
			f.pages = append(f.pages, sha256.Sum256(page))
		}
		f.size += uint64(n)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return hex.EncodeToString(h.Sum(nil)), nil
		}
		if err != nil {
			return "", err
		}
	}
}

// read fills a buffer with what is in the file from a place on.
func (f *file) read(out []byte, at uint64) error {
	end := at + uint64(len(out))
	if len(out) == 0 {
		return nil
	}
	if end < at || end > f.size {
		return fmt.Errorf("%s ends early", f.name)
	}
	first, last := at/pageBytes, (end-1)/pageBytes
	whole := make([]byte, min((last+1)*pageBytes, f.size)-first*pageBytes)
	if _, err := f.from.ReadAt(whole, int64(first*pageBytes)); err != nil && err != io.EOF {
		return err
	}
	number := first
	for page := range slices.Chunk(whole, pageBytes) {
		if sha256.Sum256(page) != f.pages[number] {
			return fmt.Errorf("%s was changed while it was being checked", f.name)
		}
		number++
	}
	copy(out, whole[at-first*pageBytes:])
	return nil
}

// shape checks that the manifest says what FORMAT.md has it say, so that whoever reads the points after an ACCEPTED can
// rely on it. It is no use to look further if it does not.
func (r *Report) shape(m *manifest) bool {
	good := true
	wrong := func(format string, a ...any) {
		good = false
		r.problem(format, a...)
	}
	in := func(part, name string) bool {
		_, listed := m.Files[name]
		return listed && strings.HasPrefix(name, part+"/")
	}
	if len(m.Points) == 0 {
		wrong("there are no points")
	}
	labels, ids := map[string]bool{}, map[string]bool{}
	for _, p := range m.Points {
		if p.Label == "" || p.ID == "" || labels[p.Label] || ids[p.ID] {
			wrong("a point has no name of its own: %q, with the ID %q", p.Label, p.ID)
		}
		labels[p.Label], ids[p.ID] = true, true
		if !in("points", p.State) {
			wrong("%s: its processor state is not among the files: %q", p.Label, p.State)
		}
		if len(p.Memory) == 0 {
			wrong("%s has no memory", p.Label)
		}
		regions := slices.SortedFunc(slices.Values(p.Memory), func(a, b space) int { return cmp.Compare(a.At, b.At) })
		for i, s := range regions {
			if s.Size == 0 {
				wrong("%s: a memory region is empty", p.Label)
			}
			if i > 0 && s.At-regions[i-1].At < regions[i-1].Size {
				wrong("%s: two memory regions overlap", p.Label)
			}
		}
		for _, s := range slices.Concat(p.Memory, p.Disks) {
			if s.Size > mostBytes || s.At > mostBytes {
				wrong("%s: %s has %d bytes at %d", p.Label, s.called(), s.Size, s.At)
			}
			for _, name := range s.Layers {
				if !in("layers", name) {
					wrong("%s: a layer of %s is not among the files: %q", p.Label, s.called(), name)
				}
			}
		}
	}
	if len(m.Changes) != max(len(m.Points)-1, 0) {
		wrong("%d comparisons were sealed for %d points", len(m.Changes), len(m.Points))
	}
	for _, c := range m.Changes {
		if !in("changes", c.File) {
			wrong("the comparison of %s and %s is not among the files: %q", c.From, c.To, c.File)
		}
	}
	return good
}

// many runs a function for 0..n-1 on every processor.
func many(n int, do func(int)) {
	var wait sync.WaitGroup
	next := make(chan int)
	for range min(n, runtime.NumCPU()) {
		wait.Go(func() {
			for i := range next {
				do(i)
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wait.Wait()
}

// run is a stretch of addresses a layer wrote.
type run struct{ at, size, place uint64 }

type layer struct {
	file *file
	runs []run
}

func (l *layer) read() error {
	broken := errors.New("it is not a whole layer")
	size := l.file.size
	if size < 24 {
		return broken
	}
	end := make([]byte, 24)
	if err := l.file.read(end, size-24); err != nil {
		return err
	}
	count, table := binary.LittleEndian.Uint64(end[0:8]), binary.LittleEndian.Uint64(end[8:16])
	if !bytes.Equal(end[16:], []byte("WSLAYER1")) || table > size-24 || (size-24-table)%24 != 0 || (size-24-table)/24 != count {
		return broken
	}
	rows := make([]byte, size-24-table)
	if err := l.file.read(rows, table); err != nil {
		return err
	}
	last := uint64(0)
	var held []run // those with bytes in the file
	for ; len(rows) > 0; rows = rows[24:] {
		x := run{binary.LittleEndian.Uint64(rows[0:8]), binary.LittleEndian.Uint64(rows[8:16]), binary.LittleEndian.Uint64(rows[16:24])}
		if x.at < last || x.size == 0 || x.at+x.size < x.at || (x.place != zeros && (x.place > table || x.size > table-x.place)) {
			return broken
		}
		if x.place != zeros {
			held = append(held, x)
		}
		last = x.at + x.size
		l.runs = append(l.runs, x)
	}
	// Seen by where their bytes are, the runs have to follow one another from the first byte to the table.
	slices.SortFunc(held, func(a, b run) int { return cmp.Compare(a.place, b.place) })
	reached := uint64(0)
	for _, x := range held {
		if x.place != reached {
			return errors.New("its runs do not use every byte once")
		}
		reached += x.size
	}
	if reached != table {
		return errors.New("its runs do not use every byte once")
	}
	return nil
}

// paint puts what the layer wrote over a buffer that starts at an address.
func (l *layer) paint(buffer []byte, at uint64) error {
	end := at + uint64(len(buffer))
	for i := sort.Search(len(l.runs), func(i int) bool { return l.runs[i].at+l.runs[i].size > at }); i < len(l.runs) && l.runs[i].at < end; i++ {
		x := l.runs[i]
		from, to := max(x.at, at), min(x.at+x.size, end)
		part := buffer[from-at : to-at]
		if x.place == zeros {
			clear(part)
		} else if err := l.file.read(part, x.place+from-x.at); err != nil {
			return err
		}
	}
	return nil
}

type pages map[uint64][sha256.Size]byte

// put lays the layers of a space one over the other, lowest first, and hashes every page that is not all zeros.
func (s *space) put(layers map[string]*layer) (pages, error) {
	touched := map[uint64]bool{}
	for _, name := range s.Layers {
		l := layers[name]
		if l == nil {
			return nil, fmt.Errorf("%s cannot be used", name)
		}
		for _, x := range l.runs {
			if x.at+x.size > s.Size {
				return nil, fmt.Errorf("%s reaches past the end", name)
			}
			if x.place == zeros { // of what only zeros were written to, there is nothing to hash
				continue
			}
			for c := x.at / chunk; c*chunk < x.at+x.size; c++ {
				touched[c] = true
			}
		}
	}
	chunks := make([]uint64, 0, len(touched))
	for c := range touched {
		chunks = append(chunks, c)
	}
	out, lock, errs := pages{}, sync.Mutex{}, make([]error, len(chunks))
	many(len(chunks), func(i int) {
		buffer, at := make([]byte, chunk), chunks[i]*chunk
		for _, name := range s.Layers {
			if err := layers[name].paint(buffer, at); err != nil {
				errs[i] = err
				return
			}
		}
		var none [pageBytes]byte
		for p := uint64(0); p < chunk/pageBytes; p++ {
			b := buffer[p*pageBytes : (p+1)*pageBytes]
			if bytes.Equal(b, none[:]) {
				continue
			}
			sum := sha256.Sum256(b)
			lock.Lock()
			out[at/pageBytes+p] = sum
			lock.Unlock()
		}
	})
	return out, errors.Join(errs...)
}

func (p pages) numbers() []uint64 {
	out := make([]uint64, 0, len(p))
	for n := range p {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

func (p pages) content() string {
	h := sha256.New()
	for _, n := range p.numbers() {
		var number [8]byte
		binary.LittleEndian.PutUint64(number[:], n)
		sum := p[n]
		h.Write(number[:])
		h.Write(sum[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (r *Report) contents(e *evidence) {
	layers := map[string]*layer{}
	for _, name := range slices.Sorted(maps.Keys(e.files)) {
		if !strings.HasPrefix(name, "layers/") {
			continue
		}
		l := &layer{file: e.files[name]}
		if err := l.read(); err != nil {
			r.problem("%s: %v", name, err)
			continue
		}
		layers[name] = l
	}
	var before []pages
	for i, p := range e.Points {
		r.Points++
		var now []pages
		for _, s := range slices.Concat(p.Memory, p.Disks) {
			got, err := s.put(layers)
			if err != nil {
				r.problem("%s: %v", p.Label, err)
				return
			}
			if got.content() != s.Content {
				r.problem("%s: %s does not hold what was sealed", p.Label, s.called())
			}
			now = append(now, got)
		}
		if i > 0 {
			r.changes(e, i, before, now)
		}
		before = now
	}
}

func (s *space) called() string {
	if s.Name != "" {
		return "disk " + s.Name
	}
	return "memory"
}

// changes compares two points page by page and holds the result against the sealed list.
func (r *Report) changes(e *evidence, i int, before, now []pages) {
	older, newer, said := e.Points[i-1], e.Points[i], e.Changes[i-1]
	pair := older.Label + " to " + newer.Label
	if said.From != older.Label || said.To != newer.Label || len(older.Memory) != len(newer.Memory) || len(older.Disks) != len(newer.Disks) {
		r.problem("%s: the sealed comparison is of other points", pair)
		return
	}
	f := e.files[said.File]
	raw := make([]byte, f.size)
	err := f.read(raw, 0)
	var c changes
	if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	if err != nil {
		r.problem("%s: the sealed comparison cannot be read: %v", pair, err)
		return
	}
	if c.From != older.ID || c.To != newer.ID || len(c.Disks) != len(newer.Disks) {
		r.problem("%s: the sealed comparison is of other points", pair)
		return
	}
	var memory []change
	for j, s := range newer.Memory {
		if older.Memory[j].At != s.At || older.Memory[j].Size != s.Size {
			r.problem("%s: the points differ in shape", pair)
			return
		}
		memory = append(memory, compare(before[j], now[j], s.At)...)
	}
	r.Pages += r.same(pair+": memory", memory, c.Pages)
	blocks := 0
	for j, s := range newer.Disks {
		if older.Disks[j].Name != s.Name || older.Disks[j].Size != s.Size || c.Disks[j].Name != s.Name {
			r.problem("%s: the points differ in shape", pair)
			return
		}
		n := len(newer.Memory) + j
		blocks += r.same(pair+": disk "+s.Name, compare(before[n], now[n], 0), c.Disks[j].Blocks)
	}
	r.Blocks += blocks
	if len(memory) != said.Pages || blocks != said.Blocks {
		r.problem("%s: the manifest counts %d pages and %d blocks, and there are %d and %d", pair, said.Pages, said.Blocks, len(memory), blocks)
	}
}

func compare(a, b pages, base uint64) []change {
	all := append(a.numbers(), b.numbers()...)
	slices.Sort(all)
	var none [pageBytes]byte
	zero := sha256.Sum256(none[:])
	sum := func(p pages, n uint64) string {
		if x, ok := p[n]; ok {
			return hex.EncodeToString(x[:])
		}
		return hex.EncodeToString(zero[:])
	}
	var out []change
	for _, n := range slices.Compact(all) {
		if x, y := sum(a, n), sum(b, n); x != y {
			out = append(out, change{base + n*pageBytes, x, y})
		}
	}
	return out
}

// same holds the changes found again against the sealed ones, and gives how many there are.
func (r *Report) same(where string, found, sealed []change) int {
	if !slices.Equal(found, sealed) {
		r.problem("%s: the points do not give the %d changes that were sealed", where, len(sealed))
	}
	return len(found)
}
