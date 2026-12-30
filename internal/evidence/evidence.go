// Package evidence seals points: it copies everything they are made of into a folder that can be read, compared and
// checked with no cluster, no pool and no root. FORMAT.md says what is in the folder.
package evidence

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/aoyamari/warmscene/internal/chain"
	"github.com/aoyamari/warmscene/internal/pool"
	"github.com/aoyamari/warmscene/internal/scene"
)

// Format names this layout of the folder.
const Format = "warmscene-evidence/1"

// Name of the file that lists all the others.
const manifestName = "manifest.json"

// Manifest says what the folder holds. The SHA-256 of its bytes is the seal: it covers every other file.
type Manifest struct {
	Format  string           `json:"format"`
	Machine string           `json:"machine"` // the machine's ID and name when the points were sealed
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

// Dir is a sealed folder, open for reading. It is a scene.Source.
type Dir struct {
	Path     string
	Manifest *Manifest
	Seal     string

	ctx context.Context // while it is being made
}

// Open opens a sealed folder and checks every file against the manifest. It does not know if the manifest itself is
// the one that was sealed: compare Seal, or use the verify command.
func Open(path string) (*Dir, error) {
	b, err := os.ReadFile(filepath.Join(path, manifestName))
	if err != nil {
		return nil, fmt.Errorf("%s is not sealed evidence: %w", path, err)
	}
	d := &Dir{Path: path, Manifest: &Manifest{}, Seal: sum(b)}
	if err := json.Unmarshal(b, d.Manifest); err != nil || d.Manifest.Format != Format {
		return nil, fmt.Errorf("%s is not evidence of the format %s", path, Format)
	}
	names := make([]string, 0, len(d.Manifest.Files))
	for name := range d.Manifest.Files {
		names = append(names, name)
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
			errs[i] = d.check(name)
		})
	}
	wait.Wait()
	return d, errors.Join(errs...)
}

func (d *Dir) check(name string) error {
	if !fs.ValidPath(name) {
		return fmt.Errorf("the evidence names a file outside its folder")
	}
	f, err := os.Open(filepath.Join(d.Path, name))
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return err
	}
	if want := d.Manifest.Files[name]; want == nil || n != want.Size || hex.EncodeToString(h.Sum(nil)) != want.SHA256 {
		return fmt.Errorf("the evidence was changed: %s is not the file that was sealed", name)
	}
	return nil
}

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
			return os.ReadFile(filepath.Join(s.dir.Path, p.State))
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
	return out, &store{dir: d, Copies: pool.Copies{File: func(name string) (string, bool) {
		_, ok := d.Manifest.Files[name]
		return filepath.Join(d.Path, name), ok && strings.HasPrefix(name, "layers/")
	}}}, nil
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
