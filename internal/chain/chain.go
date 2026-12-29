// Package chain asks the cluster's own record which layers a point is made of, and in what order. The names of the
// layers say nothing about their order, and virtax joins layers of memory, so the order is never guessed.
package chain

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// The record is virtax's own store. A small program built from virtax 0.1.24's replay code reads it (reader/ has its
// source); it works on a copy and is carried inside this binary.
//
//go:embed reader/chain-reader-0.1.24
var reader []byte

// Region is a part of the machine's memory, at the place the worker keeps it. The guest sees it elsewhere.
type Region struct {
	At     uint64   `json:"at"`
	Size   uint64   `json:"size"`
	Layers []string `json:"layers"`
}

// Disk is a block of the point.
type Disk struct {
	Name   string   `json:"name"`
	Size   uint64   `json:"size"`
	Layers []string `json:"layers"`
}

// Point is what the record says a point is made of, lowest layer first.
type Point struct {
	ID     string   `json:"point"`
	Ready  bool     `json:"ready"`
	CPUs   int      `json:"cpus"`
	Memory []Region `json:"memory"`
	Disks  []Disk   `json:"disks"`
}

// ErrOrder means the chains of the points don't stand on one another, so there is no order to give.
var ErrOrder = errors.New("the points' layers are not one chain")

// Read gives the chains of points from a worker's record (/var/lib/virtax/worker). The record is copied first and
// never opened in place.
func Read(record string, ids []string) (map[string]*Point, error) {
	tool, err := memfd(reader)
	if err != nil {
		return nil, err
	}
	defer tool.Close()
	base := "/dev/shm"
	if _, err := os.Stat(base); err != nil {
		base = ""
	}
	dir, err := os.MkdirTemp(base, "warmscene-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	var (
		wait sync.WaitGroup
		lock sync.Mutex
		out  = map[string]*Point{}
		errs []error
		slot = make(chan struct{}, 4)
	)
	for i, id := range ids {
		wait.Go(func() {
			slot <- struct{}{}
			defer func() { <-slot }()
			point, err := one(tool, record, filepath.Join(dir, fmt.Sprint(i)), id)
			lock.Lock()
			defer lock.Unlock()
			out[id], errs = point, append(errs, err)
		})
	}
	wait.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return out, nil
}

func one(tool *os.File, record, dir, id string) (*Point, error) {
	for _, part := range []string{"log", "state.rows"} {
		if err := os.CopyFS(filepath.Join(dir, part), os.DirFS(filepath.Join(record, part))); err != nil {
			return nil, fmt.Errorf("copying the cluster's record: %w", err)
		}
	}
	defer os.RemoveAll(dir)
	cmd := exec.Command("/proc/self/fd/3", dir, id)
	cmd.ExtraFiles = []*os.File{tool}
	cmd.Env = []string{}
	var said bytes.Buffer
	cmd.Stderr = &said
	answer, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("the cluster's record does not give point %s: %s", id, strings.TrimSpace(said.String()))
	}
	var p Point
	if err := json.Unmarshal(answer, &p); err != nil {
		return nil, err
	}
	if p.ID != id || !p.Ready || len(p.Memory) == 0 {
		return nil, fmt.Errorf("point %s is not ready", id)
	}
	return &p, nil
}

func memfd(b []byte) (*os.File, error) {
	name := []byte("warmscene\x00")
	fd, _, e := syscall.Syscall(319, uintptr(unsafe.Pointer(&name[0])), 0, 0) // memfd_create
	if e != 0 {
		return nil, fmt.Errorf("memfd_create: %w", e)
	}
	f := os.NewFile(fd, "chain-reader")
	if _, err := f.Write(b); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Order sorts points from the oldest. Its only ground is the chains: each point's chain must begin with the whole
// chain of the one before it. Anything else is refused.
func Order(points map[string]*Point) ([]string, error) {
	ids := make([]string, 0, len(points))
	for id := range points {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		return len(points[ids[i]].Memory[0].Layers) < len(points[ids[j]].Memory[0].Layers)
	})
	for i := 1; i < len(ids); i++ {
		if err := follows(points[ids[i-1]], points[ids[i]]); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

func follows(a, b *Point) error {
	if len(a.Memory) != len(b.Memory) || len(a.Disks) != len(b.Disks) {
		return fmt.Errorf("%w: they are of machines of different shapes", ErrOrder)
	}
	for i, x := range a.Memory {
		y := b.Memory[i]
		if x.At != y.At || x.Size != y.Size {
			return fmt.Errorf("%w: they are of machines of different shapes", ErrOrder)
		}
		if len(x.Layers) >= len(y.Layers) || !slices.Equal(x.Layers, y.Layers[:len(x.Layers)]) {
			return fmt.Errorf("%w: memory at %#x", ErrOrder, x.At)
		}
	}
	for i, x := range a.Disks {
		y := b.Disks[i]
		if x.Name != y.Name || x.Size != y.Size || len(x.Layers) > len(y.Layers) || !slices.Equal(x.Layers, y.Layers[:len(x.Layers)]) {
			return fmt.Errorf("%w: disk %s", ErrOrder, x.Name)
		}
	}
	return nil
}
