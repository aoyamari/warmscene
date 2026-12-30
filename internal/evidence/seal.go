package evidence

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/aoyamari/warmscene/internal/chain"
	"github.com/aoyamari/warmscene/internal/pool"
	"github.com/aoyamari/warmscene/internal/scene"
)

// About is what the cluster says about a point, which its layers don't.
type About struct{ Name, Captured string }

// Order is what to seal.
type Order struct {
	Machine string
	Why     string
	Points  map[string]About // by ID
	Folder  string           // must not exist yet
	Say     func(format string, a ...any)
	Context context.Context // ends the sealing early, and leaves nothing behind
}

// copier is a store that can give whole layers.
type copier interface {
	scene.Store
	Copy(kind pool.Kind, name string, to io.Writer) error
	Holds(kind pool.Kind, name string) (uint64, error)
}

// Seal writes the evidence of a few points of one machine and gives it back open. The folder appears under its name
// only once it is whole.
func Seal(from scene.Source, o Order) (*Dir, error) {
	return scene.Surely(from, func(from scene.Source) (*Dir, error) { return seal(from, o) })
}

func seal(from scene.Source, o Order) (*Dir, error) {
	if _, err := os.Lstat(o.Folder); !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s is there already", o.Folder)
	}
	ids := make([]string, 0, len(o.Points))
	for id := range o.Points {
		ids = append(ids, id)
	}
	if o.Context == nil {
		o.Context = context.Background()
	}
	chains, opened, err := from.Points(ids, &scene.Timer{})
	if err != nil {
		return nil, err
	}
	defer opened.Close()
	source, ok := opened.(copier)
	if !ok {
		return nil, errors.New("these points are sealed already")
	}
	order, err := chain.Order(chains)
	if err != nil {
		return nil, err
	}

	making := o.Folder + ".partial"
	if err := os.Mkdir(making, 0o700); err != nil {
		return nil, err
	}
	d := &Dir{Path: making, ctx: o.Context, Manifest: &Manifest{Format: Format, Machine: o.Machine, Why: o.Why, Points: []Point{}, Changes: []Changed{}, Files: map[string]*File{}}}
	done := false
	defer func() {
		if !done {
			os.RemoveAll(making)
		}
	}()
	for _, sub := range []string{"layers", "points", "changes"} {
		if err := os.Mkdir(filepath.Join(making, sub), 0o700); err != nil {
			return nil, err
		}
	}

	if err := d.copies(source, chains, order, o); err != nil {
		return nil, err
	}
	o.Say("copied %d layers, %.0f MiB", len(d.Manifest.Files)-len(order), float64(d.bytes())/(1<<20))
	if err := d.contents(order); err != nil {
		return nil, err
	}
	o.Say("hashed what each point holds")
	for i := 1; i < len(order); i++ {
		if err := d.compare(i); err != nil {
			return nil, err
		}
		c := d.Manifest.Changes[i-1]
		o.Say("%s to %s: %d pages and %d blocks changed", c.From, c.To, c.Pages, c.Blocks)
	}

	d.Manifest.Sealed = time.Now().UTC().Format(time.RFC3339)
	b, err := json.MarshalIndent(d.Manifest, "", " ")
	if err != nil {
		return nil, err
	}
	if _, err := d.write(manifestName, func(w io.Writer) error { _, err := w.Write(append(b, '\n')); return err }); err != nil {
		return nil, err
	}
	d.Seal = sum(append(b, '\n'))
	for _, sub := range []string{"layers", "points", "changes", "."} {
		if err := settle(filepath.Join(making, sub)); err != nil {
			return nil, err
		}
	}
	if err := os.Rename(making, o.Folder); err != nil {
		return nil, err
	}
	done, d.Path = true, o.Folder
	return d, settle(filepath.Dir(filepath.Clean(o.Folder)))
}

// settle makes sure a folder's names are on the disk.
func settle(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func (d *Dir) bytes() (n int64) {
	for _, f := range d.Manifest.Files {
		n += f.Size
	}
	return n
}

// counted hashes and counts what goes through it.
type counted struct {
	ctx context.Context
	to  io.Writer
	h   hash.Hash
	n   int64
}

func (c *counted) Write(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.to.Write(b)
	c.h.Write(b[:n])
	c.n += int64(n)
	return n, err
}

// write makes one new file and gives its size and hash.
func (d *Dir) write(name string, fill func(io.Writer) error) (*File, error) {
	f, err := os.OpenFile(filepath.Join(d.Path, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	c := &counted{ctx: d.ctx, to: f, h: sha256.New()}
	w := bufio.NewWriterSize(c, 1<<20)
	if err := fill(w); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if err := errors.Join(w.Flush(), f.Sync()); err != nil {
		return nil, err
	}
	return &File{Size: c.n, SHA256: hex.EncodeToString(c.h.Sum(nil))}, nil
}

// copies writes the layers and the processor states, and lists the points by the files they are in now.
func (d *Dir) copies(from copier, chains map[string]*chain.Point, order []string, o Order) error {
	type job struct {
		kind       pool.Kind
		name, file string
	}
	var jobs []job
	files := map[string]string{}
	place := func(kind pool.Kind, layers []string) []string {
		out := []string{}
		for _, name := range layers {
			key := string(kind) + " " + name
			if files[key] == "" {
				files[key] = fmt.Sprintf("layers/%03d-%s", len(files), kind)
				jobs = append(jobs, job{kind, name, files[key]})
			}
			out = append(out, files[key])
		}
		return out
	}
	for i, id := range order {
		c, label := chains[id], fmt.Sprintf("P%d", i)
		p := Point{Label: label, ID: id, Name: o.Points[id].Name, Captured: o.Points[id].Captured, CPUs: c.CPUs, State: "points/" + label + ".state", Memory: []Region{}, Disks: []Disk{}}
		for _, r := range c.Memory {
			p.Memory = append(p.Memory, Region{At: r.At, Size: r.Size, Layers: place(pool.Memory, r.Layers)})
		}
		for _, x := range c.Disks {
			p.Disks = append(p.Disks, Disk{Name: x.Name, Size: x.Size, Layers: place(pool.Disk, x.Layers)})
		}
		d.Manifest.Points = append(d.Manifest.Points, p)
		state, err := from.State(id)
		if err != nil {
			return err
		}
		f, err := d.write(p.State, func(w io.Writer) error { _, err := w.Write(state); return err })
		if err != nil {
			return err
		}
		d.Manifest.Files[p.State] = f
	}
	var need uint64
	for _, j := range jobs {
		n, err := from.Holds(j.kind, j.name)
		if err != nil {
			return err
		}
		need += n
	}
	var disk syscall.Statfs_t
	if err := syscall.Statfs(d.Path, &disk); err != nil {
		return err
	}
	if free := disk.Bavail * uint64(disk.Bsize); need > free {
		return fmt.Errorf("the evidence is up to %d MiB, and there are only %d MiB free for it", need>>20, free>>20)
	}
	var (
		wait sync.WaitGroup
		lock sync.Mutex
		errs = make([]error, len(jobs))
		slot = make(chan struct{}, 3)
	)
	for i, j := range jobs {
		wait.Go(func() {
			slot <- struct{}{}
			defer func() { <-slot }()
			f, err := d.write(j.file, func(w io.Writer) error { return from.Copy(j.kind, j.name, w) })
			if errs[i] = err; err != nil {
				return
			}
			f.Layer = j.name
			lock.Lock()
			d.Manifest.Files[j.file] = f
			lock.Unlock()
		})
	}
	wait.Wait()
	return errors.Join(errs...)
}

// contents hashes every memory region and disk of every point, read back from the copies.
func (d *Dir) contents(order []string) error {
	_, s, err := d.Points(order, &scene.Timer{})
	if err != nil {
		return err
	}
	defer s.Close()
	older := map[int]*pool.Sums{}
	for _, p := range d.Manifest.Points {
		next := 0
		add := func(x *pool.Space, err error, content *string) error {
			if err = errors.Join(err, d.ctx.Err()); err != nil {
				return err
			}
			sums, err := x.Sums(older[next])
			if err != nil {
				return err
			}
			older[next], *content = sums, sums.Content()
			next++
			return nil
		}
		for i := range p.Memory {
			r := &p.Memory[i]
			x, err := s.Memory(r.At, r.Size, r.Layers)
			if err := add(x, err, &r.Content); err != nil {
				return err
			}
		}
		for i := range p.Disks {
			v := &p.Disks[i]
			x, err := s.Disk(v.Name, v.Size, v.Layers)
			if err := add(x, err, &v.Content); err != nil {
				return err
			}
		}
	}
	return nil
}

// compare seals what changed between a point and the one before it.
func (d *Dir) compare(i int) error {
	if err := d.ctx.Err(); err != nil {
		return err
	}
	a, b := d.Manifest.Points[i-1], d.Manifest.Points[i]
	diff, err := scene.Compare(d, a.ID, b.ID)
	if err != nil {
		return err
	}
	c := Changed{From: a.Label, To: b.Label, File: fmt.Sprintf("changes/%s-%s.json", a.Label, b.Label), Pages: len(diff.Pages)}
	for _, x := range diff.Disks {
		c.Blocks += len(x.Blocks)
	}
	f, err := d.write(c.File, func(w io.Writer) error { return json.NewEncoder(w).Encode(scene.Record(diff)) })
	if err != nil {
		return err
	}
	d.Manifest.Files[c.File] = f
	d.Manifest.Changes = append(d.Manifest.Changes, c)
	return nil
}
