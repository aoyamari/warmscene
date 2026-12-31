package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aoyamari/warmscene/internal/chain"
	"github.com/aoyamari/warmscene/internal/evidence"
	"github.com/aoyamari/warmscene/internal/ext4test"
	"github.com/aoyamari/warmscene/internal/guest"
	"github.com/aoyamari/warmscene/internal/guesttest"
	"github.com/aoyamari/warmscene/internal/pool"
	"github.com/aoyamari/warmscene/internal/pooltest"
	"github.com/aoyamari/warmscene/internal/scene"
)

type worker struct {
	path   string
	points map[string]*chain.Point
}

func (w worker) Points([]string, *scene.Timer) (map[string]*chain.Point, scene.Store, error) {
	store, err := pool.Open(w.path)
	return w.points, store, err
}

// sealed is evidence of one point of a machine, open, and the machine.
func sealed(t *testing.T, more bool) (*evidence.Dir, *guesttest.Machine) {
	t.Helper()
	g, image := guesttest.New(t, more), pooltest.New(t)
	image.Whole("memory", g.Memory)
	image.Disk("disk", pooltest.Page{Number: 1, Fill: 7})
	image.State("point", g.State)
	from := worker{image.Path, map[string]*chain.Point{"point": {ID: "point", Ready: true, CPUs: 1,
		Memory: []chain.Region{{Size: uint64(len(g.Memory)), Layers: []string{"memory"}}},
		Disks:  []chain.Disk{{Name: "data", Size: uint64(len(ext4test.Tiny())), Layers: []string{"disk"}}}}}}
	made, err := evidence.Seal(from, evidence.Order{Folder: filepath.Join(t.TempDir(), "evidence"), Points: map[string]evidence.About{"point": {}}, Say: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	made.Close()
	d, err := evidence.Open(made.Path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d, g
}

// A listing is all of it or nothing. The evidence is written to after it was opened, in a page that is not read before the
// kernel is known and every page of every process has been found.
func TestMapsPrintsAllOrNothing(t *testing.T) {
	for _, more := range []bool{false, true} { // some lines, and more than are printed at once
		for _, names := range []bool{false, true} {
			t.Run(fmt.Sprintf("more %v, names %v", more, names), func(t *testing.T) {
				var out strings.Builder
				old := stdout
				stdout = &out
				t.Cleanup(func() { stdout = old })

				d, g := sealed(t, more)
				var want strings.Builder
				for _, x := range g.Maps {
					fmt.Fprintf(&want, "%d %x %x", guesttest.PID, x.Virtual, x.Physical)
					if names {
						fmt.Fprint(&want, " "+guesttest.Name)
					}
					fmt.Fprintln(&want)
				}
				if (want.Len() > 2*4096) != more {
					t.Fatalf("%d bytes are not what this is to be tried with", want.Len())
				}
				if err := printMaps(d, "point", names); err != nil || out.String() != want.String() {
					t.Fatalf("%v, and printed %d bytes of %d", err, out.Len(), want.Len())
				}
				out.Reset()

				again, err := evidence.Open(d.Path)
				if err != nil {
					t.Fatal(err)
				}
				defer again.Close()
				spoil(t, filepath.Join(d.Path, "layers", "000-memory"), g)
				late(t, again, g)
				err = printMaps(again, "point", names)
				if err == nil || !strings.Contains(err.Error(), "was changed while it was in use: layers/000-memory") {
					t.Errorf("no error: %v", err)
				}
				if out.Len() > 0 {
					t.Errorf("printed %d bytes of %d", out.Len(), want.Len())
				}
			})
		}
	}
}

// spoil changes a byte of the superblock's page in the copy of the memory.
func spoil(t *testing.T, name string, g *guesttest.Machine) {
	t.Helper()
	f, err := os.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	at := g.Find(b)
	if err != nil || at < 0 {
		t.Fatal("no superblock", err)
	}
	if _, err := f.WriteAt([]byte{1}, int64(at)); err != nil {
		t.Fatal(err)
	}
}

// late makes sure that the page is missed no earlier than it is to be: when the disks are asked about.
func late(t *testing.T, d *evidence.Dir, g *guesttest.Machine) {
	t.Helper()
	points, store, err := d.Points([]string{"point"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := points["point"].Memory[0]
	memory, err := store.Memory(r.At, r.Size, r.Layers)
	if err != nil {
		t.Fatal(err)
	}
	k, err := guest.Open([]guest.Region{{Size: r.Size, ReaderAt: memory}}, g.State)
	if err != nil || k.Failed() != nil {
		t.Fatalf("missed too early: %v", err)
	}
	if k.Mounts(); k.Failed() == nil {
		t.Fatal("not missed at all")
	}
}
