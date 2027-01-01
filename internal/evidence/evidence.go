// Package evidence seals points: it copies everything they are made of into a folder that can be read, compared and
// checked with no cluster, no pool and no root. FORMAT.md says what is in the folder.
package evidence

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/aoyamari/warmscene/internal/chain"
	"github.com/aoyamari/warmscene/internal/pool"
	"github.com/aoyamari/warmscene/internal/scene"
	"github.com/aoyamari/warmscene/internal/support"
)

// Format names this layout of the folder.
const Format = "warmscene-evidence/1"

// Name of the file that lists all the others.
const manifestName = "manifest.json"

// Manifest says what the folder holds. The SHA-256 of its bytes is the seal: it covers every other file.
type Manifest struct {
	Format  string           `json:"format"`
	Virtax  string           `json:"virtax,omitempty"` // the release the points are of
	Machine string           `json:"machine"`          // the machine's ID and name when the points were sealed
	Why     string           `json:"why,omitempty"`
	Sealed  string           `json:"sealed"` // when, in UTC, by the clock of the worker
	Points  []Point          `json:"points"` // oldest first
	Changes []Changed        `json:"changes"`
	Files   map[string]*File `json:"files"` // every file of the folder but this one
}

// Point is one captured moment.
type Point struct {
	Label    string   `json:"label"` // P0, P1 and so on
	ID       string   `json:"id"`
	Name     string   `json:"name,omitempty"`
	Captured string   `json:"captured,omitempty"` // as the cluster says
	CPUs     int      `json:"cpus"`
	State    string   `json:"state"` // file with the processors and devices
	Memory   []Region `json:"memory"`
	Disks    []Disk   `json:"disks"`
}

// Region is a part of the machine's memory, put together from layers, lowest first.
type Region struct {
	At      uint64   `json:"at"`
	Size    uint64   `json:"size"`
	Layers  []string `json:"layers"`
	Content string   `json:"content"` // one hash of all its pages
}

// Disk is a disk, put together the same way.
type Disk struct {
	Name    string   `json:"name"`
	Size    uint64   `json:"size"`
	Layers  []string `json:"layers"`
	Content string   `json:"content"`
}

// Changed is the comparison of a point with the one before it.
type Changed struct {
	From   string `json:"from"`
	To     string `json:"to"`
	File   string `json:"file"`
	Pages  int    `json:"pages"`
	Blocks int    `json:"blocks"`
}

// File is one file of the folder.
type File struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Layer  string `json:"layer,omitempty"` // virtax's name of the layer this is a copy of
}

// Dir is a sealed folder, open for reading. It is a scene.Source. Its files are opened once, when the folder is, and what
// is read later is held against the sums of then.
type Dir struct {
	Path     string
	Manifest *Manifest
	Seal     string

	root *os.Root
	lock sync.Mutex // of the files here and in the manifest, while it is being made
	kept map[string]*kept
	ctx  context.Context // while it is being made
}

// Open opens a sealed folder and checks every file against the manifest. It does not know if the manifest itself is
// the one that was sealed: compare Seal, or use the verify command.
//
// Evidence can come from someone else, and is often read by root on a worker. So a folder with anything in it but the
// plain files the manifest lists is refused, and so is a manifest that names a file anywhere but in the part of the
// folder it belongs in. Nothing is hashed, let alone used, before all of that is in order.
func Open(path string) (*Dir, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, fmt.Errorf("%s is not sealed evidence: %w", path, err)
	}
	d := &Dir{Path: path, Manifest: &Manifest{}, root: root, kept: map[string]*kept{}}
	if err := d.open(); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func (d *Dir) open() error {
	f, err := plain(d.root, manifestName)
	if err != nil {
		return fmt.Errorf("%s is not sealed evidence: %w", d.Path, err)
	}
	b, err := io.ReadAll(f)
	f.Close()
	if err != nil {
		return err
	}
	d.Seal = sum(b)
	if err := json.Unmarshal(b, d.Manifest); err != nil || d.Manifest.Format != Format {
		return fmt.Errorf("%s is not evidence of the format %s", d.Path, Format)
	}
	if err := support.Evidence(d.Manifest.Virtax); err != nil {
		return err
	}
	if err := d.Manifest.check(); err != nil {
		return err
	}
	if err := d.inventory(); err != nil {
		return err
	}
	names := make([]string, 0, len(d.Manifest.Files))
	for name := range d.Manifest.Files {
		names = append(names, name)
	}
	slices.Sort(names)
	opened := make([]*os.File, len(names))
	defer func() {
		for i, f := range opened {
			if f != nil && d.kept[names[i]] == nil {
				f.Close()
			}
		}
	}()
	for i, name := range names {
		if opened[i], err = plain(d.root, name); err != nil {
			return err
		}
	}
	var (
		wait sync.WaitGroup
		errs = make([]error, len(names))
		slot = make(chan struct{}, 4)
	)
	for i, name := range names {
		wait.Go(func() {
			slot <- struct{}{}
			defer func() { <-slot }()
			k, err := keep(name, opened[i])
			if want := d.Manifest.Files[name]; err == nil && (k.size != want.Size || k.hash != want.SHA256) {
				err = fmt.Errorf("the evidence was changed: %s is not the file that was sealed", name)
			}
			if errs[i] = err; err == nil {
				d.lock.Lock()
				d.kept[name] = k
				d.lock.Unlock()
			}
		})
	}
	wait.Wait()
	return errors.Join(errs...)
}

// inventory refuses a folder that has anything in it but the plain files of the manifest, or not all of them.
func (d *Dir) inventory() error {
	found := map[string]bool{}
	err := fs.WalkDir(d.root.FS(), ".", func(name string, e fs.DirEntry, err error) error {
		switch {
		case err != nil || e.IsDir():
			return err
		case !e.Type().IsRegular():
			return fmt.Errorf("the evidence was changed: %s is not a plain file", name)
		case name != manifestName && d.Manifest.Files[name] == nil:
			return fmt.Errorf("the evidence was changed: %s was not sealed", name)
		}
		found[name] = true
		return nil
	})
	if err != nil {
		return err
	}
	for name := range d.Manifest.Files {
		if !found[name] {
			return fmt.Errorf("the evidence was changed: %s is missing", name)
		}
	}
	return nil
}

// Close closes the folder and its files. Nothing can be read from its points after that.
func (d *Dir) Close() error {
	errs := []error{d.root.Close()}
	for _, k := range d.kept {
		errs = append(errs, k.file.Close())
	}
	return errors.Join(errs...)
}

// check holds what the manifest says against what a sealed one can say, so that nothing after it needs to.
func (m *Manifest) check() error {
	wrong := func(format string, a ...any) error {
		return fmt.Errorf("the manifest is not one that was sealed: "+format, a...)
	}
	in := func(part, name string) bool { return m.Files[name] != nil && strings.HasPrefix(name, part+"/") }
	for name, f := range m.Files {
		if !fs.ValidPath(name) {
			return wrong("it names a file outside its folder: %s", name)
		}
		if f == nil {
			return wrong("it has no sum of %s", name)
		}
	}
	labels, ids := map[string]bool{}, map[string]bool{}
	for _, p := range m.Points {
		if p.Label == "" || p.ID == "" || labels[p.Label] || ids[p.ID] {
			return wrong("two points are called %q, or have the ID %q", p.Label, p.ID)
		}
		labels[p.Label], ids[p.ID] = true, true
		if !in("points", p.State) {
			return wrong("the processor state of %s is not one of its files: %s", p.Label, p.State)
		}
		if len(p.Memory) == 0 {
			return wrong("%s has no memory", p.Label)
		}
		var spaces []Region
		spaces = append(spaces, p.Memory...)
		for _, x := range p.Disks {
			spaces = append(spaces, Region{Size: x.Size, Layers: x.Layers})
		}
		for _, x := range spaces {
			if x.At > mostBytes || x.Size > mostBytes {
				return wrong("%s has %d bytes at %d", p.Label, x.Size, x.At)
			}
			for _, name := range x.Layers {
				if !in("layers", name) {
					return wrong("a layer of %s is not one of its files: %s", p.Label, name)
				}
			}
		}
		parts, end := slices.Clone(p.Memory), uint64(0)
		slices.SortFunc(parts, func(a, b Region) int { return cmp.Compare(a.At, b.At) })
		for _, r := range parts {
			if r.Size == 0 {
				return wrong("a memory region of %s is empty", p.Label)
			}
			if r.At < end {
				return wrong("two memory regions of %s overlap", p.Label)
			}
			end = r.At + r.Size
		}
	}
	for _, c := range m.Changes {
		if !in("changes", c.File) {
			return wrong("the comparison of %s and %s is not one of its files: %s", c.From, c.To, c.File)
		}
	}
	return nil
}

// mostBytes is far more than any memory or disk has. Sums of two sizes below it are never too large for a number.
const mostBytes = 1 << 60

// Find gives the ID of a point from its label, its ID or its name.
func (d *Dir) Find(what string) (string, error) {
	var found []string
	for _, p := range d.Manifest.Points {
		if p.Label == what || p.ID == what || p.Name == what {
			found = append(found, p.ID)
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("%d points of the evidence are called %q", len(found), what)
	}
	return found[0], nil
}

// store reads points from the copies of their layers.
type store struct {
	pool.Copies
	dir *Dir
}

func (s *store) State(id string) ([]byte, error) {
	for _, p := range s.dir.Manifest.Points {
		if p.ID == id {
			k, err := s.dir.file(p.State)
			if err != nil {
				return nil, err
			}
			return k.all()
		}
	}
	return nil, fmt.Errorf("the evidence has no point %s", id)
}

// Points gives the chains from the manifest. Layers go by the names of their files here.
func (d *Dir) Points(ids []string, _ *scene.Timer) (map[string]*chain.Point, scene.Store, error) {
	out := map[string]*chain.Point{}
	for _, p := range d.Manifest.Points {
		if !slices.Contains(ids, p.ID) {
			continue
		}
		x := &chain.Point{ID: p.ID, Ready: true, CPUs: p.CPUs}
		for _, r := range p.Memory {
			x.Memory = append(x.Memory, chain.Region{At: r.At, Size: r.Size, Layers: r.Layers})
		}
		for _, v := range p.Disks {
			x.Disks = append(x.Disks, chain.Disk{Name: v.Name, Size: v.Size, Layers: v.Layers})
		}
		out[p.ID] = x
	}
	for _, id := range ids {
		if out[id] == nil {
			return nil, nil, fmt.Errorf("the evidence has no point %s", id)
		}
	}
	file := func(name string) (pool.File, error) { return d.file(name) }
	return out, &store{dir: d, Copies: pool.Copies{File: file}}, nil
}

func (d *Dir) file(name string) (*kept, error) {
	d.lock.Lock()
	defer d.lock.Unlock()
	if k := d.kept[name]; k != nil {
		return k, nil
	}
	return nil, fmt.Errorf("the evidence has no file %s", name)
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
