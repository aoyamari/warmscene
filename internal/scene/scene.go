// Package scene puts the parts together: it opens points, says what changed between two of them, and names each change:
// the process a page belonged to, the file a block belongs to.
package scene

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aoyamari/warmscene/internal/chain"
	"github.com/aoyamari/warmscene/internal/ext4"
	"github.com/aoyamari/warmscene/internal/guest"
	"github.com/aoyamari/warmscene/internal/pool"
)

// Store has the layers and processor states of points: a worker's pool, or sealed evidence.
type Store interface {
	Memory(at, size uint64, layers []string) (*pool.Space, error)
	Disk(name string, size uint64, layers []string) (*pool.Space, error)
	State(point string) ([]byte, error)
	Close() error
}

// Source knows what points are made of, and has the store their layers are in.
type Source interface {
	Points(ids []string, timer *Timer) (map[string]*chain.Point, Store, error)
}

// Worker is a worker's own files. Nothing in them is ever written.
type Worker struct {
	Pool   string // the pool file
	Record string // the worker's copy of the cluster's record

	Installed string // where virtax's installer notes what it installed

	Context context.Context // ends the reading of the record early; nil never does

	whole bool // take nothing from before, and look at every segment of the pool
}

// ThisWorker is where virtax-worker 0.1.24 keeps them.
var ThisWorker = Worker{Pool: "/var/lib/virtax/pool.img", Record: "/var/lib/virtax/worker", Installed: "/var/lib/virtax"}

// Points reads the chains from the cluster's record, which also says where in the pool their layers are.
func (w Worker) Points(ids []string, timer *Timer) (map[string]*chain.Point, Store, error) {
	ctx := w.Context
	if ctx == nil {
		ctx = context.Background()
	}
	if w.whole {
		points, err := chain.ReadWhole(ctx, w.Record, ids)
		if err != nil {
			return nil, nil, err
		}
		timer.done("order, all of the record")
		p, err := pool.Open(w.Pool)
		if err != nil {
			return nil, nil, err
		}
		timer.done("pool, every segment")
		return points, p, nil
	}
	points, err := chain.Read(ctx, w.Record, ids)
	if err != nil {
		return nil, nil, err
	}
	timer.done("order")
	p, err := pool.OpenAt(w.Pool, places(points), layers(points))
	if err != nil {
		return nil, nil, err
	}
	timer.done("pool")
	return points, p, nil
}

// Surely does something with points, and once more if the pool does not hold what it should: then what was known of the
// points may be old, so the second time the record and the pool are read from end to end.
func Surely[T any](from Source, do func(Source) (T, error)) (T, error) {
	out, err := do(from)
	if w, ok := from.(Worker); ok && !w.whole && errors.Is(err, pool.ErrCorrupt) {
		w.whole = true
		return do(w)
	}
	return out, err
}

func places(points map[string]*chain.Point) []int64 {
	var out []int64
	for _, p := range points {
		out = append(out, p.Places...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func layers(points map[string]*chain.Point) []pool.Layer {
	var out []pool.Layer
	for id, p := range points {
		out = append(out, pool.Layer{Kind: pool.State, Name: id})
		for _, r := range p.Memory {
			for _, name := range r.Layers {
				out = append(out, pool.Layer{Kind: pool.Memory, Name: name})
			}
		}
		for _, d := range p.Disks {
			for _, name := range d.Layers {
				out = append(out, pool.Layer{Kind: pool.Disk, Name: name})
			}
		}
	}
	return out
}

// Moment is one point, opened.
type Moment struct {
	ID     string
	Point  *chain.Point
	Memory []*pool.Space
	Disks  []*Disk

	Kernel       *guest.Kernel
	KernelReason string // why there is none
}

// Disk is a disk of a point and the filesystem on it, if it has one Warmscene can read.
type Disk struct {
	*pool.Space
	FS     *ext4.FS
	Reason string // why there is none
	Mount  string
}

// Timer notes how long each stage took.
type Timer struct {
	last   time.Time
	Stages []Stage
}

// Stage is one part of the work.
type Stage struct {
	Name    string  `json:"name"`
	Seconds float64 `json:"seconds"`
}

func newTimer() *Timer { return &Timer{last: time.Now()} }

func (t *Timer) done(name string) {
	now := time.Now()
	t.Stages = append(t.Stages, Stage{name, float64(now.Sub(t.last).Milliseconds()) / 1000})
	t.last = now
}

// Open opens points, oldest first. It refuses points that are not one chain.
func Open(from Source, ids []string, timer *Timer) (Store, []*Moment, error) {
	points, store, err := from.Points(ids, timer)
	if err != nil {
		return nil, nil, err
	}
	out, err := moments(store, points)
	if err != nil {
		store.Close()
		return nil, nil, err
	}
	timer.done("layers")
	return store, out, nil
}

func moments(store Store, points map[string]*chain.Point) ([]*Moment, error) {
	order, err := chain.Order(points)
	if err != nil {
		return nil, err
	}
	var out []*Moment
	for _, id := range order {
		m := &Moment{ID: id, Point: points[id]}
		for _, r := range m.Point.Memory {
			s, err := store.Memory(r.At, r.Size, r.Layers)
			if err != nil {
				return nil, err
			}
			m.Memory = append(m.Memory, s)
		}
		for _, d := range m.Point.Disks {
			s, err := store.Disk(d.Name, d.Size, d.Layers)
			if err != nil {
				return nil, err
			}
			m.Disks = append(m.Disks, &Disk{Space: s})
		}
		out = append(out, m)
	}
	return out, nil
}

// Explain reads the guest's kernel and filesystems. What cannot be read is left unnamed, with the reason: a kernel or
// a filesystem that is not known is no error, and is never guessed at. Damaged data is an error, and so is a point that is not
// all there. It makes no difference how late that turns out: with an error, nothing of the moment is to be used.
func (m *Moment) Explain(from Store) error {
	state, err := from.State(m.ID)
	if err != nil {
		return err
	}
	var regions []guest.Region
	for _, s := range m.Memory {
		regions = append(regions, guest.Region{At: s.At, Size: s.Size, ReaderAt: s})
	}
	m.Kernel, err = guest.Open(regions, state)
	if errors.Is(err, guest.ErrUnknown) {
		m.KernelReason, err = err.Error(), nil
	}
	if err != nil {
		return err
	}
	for i, d := range m.Disks {
		d.FS, err = ext4.Open(d, d.Size)
		if errors.Is(err, ext4.ErrUnsupported) {
			d.Reason, d.FS, err = err.Error(), nil, nil
		}
		if err != nil {
			return fmt.Errorf("disk %s: %w", d.Name, err)
		}
		if d.FS != nil {
			d.Mount = d.FS.LastMounted
		}
		if m.Kernel != nil {
			// Virtax gives a machine its disks in the point's order: vda, vdb and so on.
			if where, ok := m.Kernel.Mounts()[device(i)]; ok {
				d.Mount = where
			}
		}
	}
	if m.Kernel != nil {
		return m.Kernel.Failed()
	}
	return nil
}

func device(i int) string { return "vd" + string(rune('a'+i)) }

// Page is a page whose bytes changed.
type Page struct {
	pool.Change        // At is its place in the machine's memory as the point keeps it
	Address     uint64 // where the guest sees it, in its physical memory
	Was, Now    guest.Page
	Had         bool // the file it is of now was in the older point's memory already
}

// Block is a block of a disk whose bytes changed.
type Block struct {
	pool.Change
	Was, Now []ext4.Owner
}

// DiskDiff is what changed on one disk.
type DiskDiff struct {
	Name, Mount, Reason string
	Compared            pool.Compared
	Blocks              []Block
	before, after       *Disk
}

// Diff is everything that changed between two points.
type Diff struct {
	A, B     *Moment
	Compared pool.Compared
	Pages    []Page
	Disks    []*DiskDiff
	Left     map[string]*Left // by the keys of the processes that ended
	Stages   []Stage
}

// Compare says what changed between two points, and what each change was.
func Compare(from Source, a, b string) (*Diff, error) {
	if a == b {
		return nil, fmt.Errorf("both points are %s: a comparison is of two", a)
	}
	return Surely(from, func(from Source) (*Diff, error) { return comparePoints(from, a, b) })
}

func comparePoints(from Source, a, b string) (*Diff, error) {
	timer := newTimer()
	store, moments, err := Open(from, []string{a, b}, timer)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	if moments[0].ID != a {
		return nil, fmt.Errorf("%s was captured after %s: give the older point first", a, b)
	}
	return compare(store, moments[0], moments[1], timer)
}

func compare(store Store, a, b *Moment, timer *Timer) (*Diff, error) {
	d := &Diff{A: a, B: b}
	var pages []pool.Change
	for i := range a.Memory {
		changes, how, err := pool.Diff(a.Memory[i], b.Memory[i])
		if err != nil {
			return nil, err
		}
		pages = append(pages, changes...)
		d.Compared.SharedLayers = how.SharedLayers
		d.Compared.Candidates += how.Candidates
		d.Compared.Read += how.Read
	}
	timer.done("memory")
	for i := range a.Disks {
		changes, how, err := pool.Diff(a.Disks[i].Space, b.Disks[i].Space)
		if err != nil {
			return nil, err
		}
		dd := &DiskDiff{Name: a.Disks[i].Name, Compared: how, before: a.Disks[i], after: b.Disks[i]}
		for _, c := range changes {
			dd.Blocks = append(dd.Blocks, Block{Change: c})
		}
		d.Disks = append(d.Disks, dd)
	}
	timer.done("disks")

	failed := make(chan error, 2)
	for _, m := range []*Moment{a, b} {
		go func() { failed <- m.Explain(store) }()
	}
	if err := errors.Join(<-failed, <-failed); err != nil {
		return nil, err
	}
	timer.done("guest")
	for _, c := range pages {
		x := Page{Change: c}
		x.Was, _ = a.what(c.At)
		x.Now, x.Address = b.what(c.At)
		x.Had = x.Now.File != nil && a.Kernel != nil && a.Kernel.Had(x.Now.File)
		d.Pages = append(d.Pages, x)
	}
	for i := range d.Pages {
		a.settle(d.Pages[i].Was.File)
		b.settle(d.Pages[i].Now.File)
	}
	d.follow()
	for _, m := range []*Moment{a, b} {
		if m.Kernel != nil && m.Kernel.Failed() != nil {
			return nil, m.Kernel.Failed()
		}
	}
	for _, dd := range d.Disks {
		dd.Mount, dd.Reason = dd.after.Mount, dd.after.Reason
		for i := range dd.Blocks {
			if fs := dd.before.FS; fs != nil {
				dd.Blocks[i].Was = fs.Owners(dd.Blocks[i].At, pool.PageSize)
			}
			if fs := dd.after.FS; fs != nil {
				dd.Blocks[i].Now = fs.Owners(dd.Blocks[i].At, pool.PageSize)
			}
		}
	}
	timer.done("names")
	d.Stages = timer.Stages
	return d, nil
}

// what says what a page was, from its place in the machine's memory, and gives its guest physical address.
func (m *Moment) what(kept uint64) (guest.Page, uint64) {
	if m.Kernel == nil {
		return guest.Page{}, 0
	}
	at, ok := m.Kernel.Address(kept)
	if !ok {
		return guest.Page{Kind: guest.KindKernel}, 0
	}
	return m.Kernel.What(at / pool.PageSize), at
}

// settle gives a cached file its full path where the kernel's own names are not enough: when only the disk says where
// its filesystem is mounted, and when the kernel, short of memory, let go of a file's name and kept its contents.
func (m *Moment) settle(c *guest.Cached) {
	if c == nil || c.Placed {
		return
	}
	for i, d := range m.Disks {
		if c.Device != device(i) {
			continue
		}
		if c.Path == "" && d.FS != nil {
			c.Path = nameOnDisk(c, d.FS.Files()[uint32(c.Number)])
		}
		if strings.HasPrefix(c.Path, "/") {
			c.Path, c.Placed = at(d.Mount, c.Path), true
		}
	}
}

// nameOnDisk gives a name of a file in memory from the disk of the same moment, if both speak of the same file. A
// number that the disk still gives to an older file, or a file that has changed since, gets no name.
func nameOnDisk(c *guest.Cached, n *ext4.Inode) string {
	if n == nil || len(n.Paths) == 0 || c.Size != n.Size || c.Links != uint32(n.Links) || c.Mode != n.Mode {
		return ""
	}
	return n.Paths[0]
}

// at gives a path from the root of the machine.
func at(mount, path string) string { return filepath.Join("/", mount, path) }

// Kernel opens the guest kernel of one point. The store it reads from is to be closed after it.
func Kernel(from Source, id string) (*guest.Kernel, Store, error) {
	var store Store
	kernel, err := Surely(from, func(from Source) (*guest.Kernel, error) {
		opened, moments, err := Open(from, []string{id}, newTimer())
		if err != nil {
			return nil, err
		}
		m := moments[0]
		if err = m.Explain(opened); err == nil && m.Kernel == nil {
			err = errors.New(m.KernelReason)
		}
		if err != nil {
			opened.Close()
			return nil, err
		}
		store = opened
		return m.Kernel, nil
	})
	return kernel, store, err
}
