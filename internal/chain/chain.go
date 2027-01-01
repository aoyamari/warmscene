// Package chain asks the cluster's own record which layers a point is made of, and in what order. The names of the
// layers say nothing about their order, and virtax joins layers of memory, so the order is never guessed.
package chain

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/aoyamari/warmscene/internal/support"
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
	ID     string   `json:"id,omitempty"` // the record's name for it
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
	Places []int64  `json:"places,omitempty"` // of the segments of its layers and of its state, in the pool
}

func (p *Point) check(id string) error {
	if p == nil || p.ID != id || !p.Ready || len(p.Memory) == 0 {
		return fmt.Errorf("point %s is not ready", id)
	}
	return nil
}

// copies is held while a copy of a record is on this computer.
var copies sync.RWMutex

// Settle waits until every copy of a record is removed, and lets no new one be made. It is for a program that is about
// to end.
func Settle() { copies.Lock() }

// ErrOrder means the chains of the points don't stand on one another, so there is no order to give.
var ErrOrder = errors.New("the points' layers are not one chain")

// Read gives the chains of points from a worker's record (/var/lib/virtax/worker). It uses what an earlier call read if
// the record has not changed about these points since.
func Read(ctx context.Context, record string, ids []string) (map[string]*Point, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if points := recall(record, ids); points != nil {
		return points, nil
	}
	return ReadWhole(ctx, record, ids)
}

// Try reads the whole record and asks it for nothing. What it cannot read, no point can be read from later.
func Try(ctx context.Context, record string) error {
	_, err := ReadWhole(ctx, record, nil)
	return err
}

// ReadWhole reads the whole record. The record is copied first and never opened in place. If the context ends, the copy
// is removed before ReadWhole gives up.
func ReadWhole(ctx context.Context, record string, ids []string) (map[string]*Point, error) {
	copies.RLock()
	defer copies.RUnlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tool, err := memfd(reader)
	if err != nil {
		return nil, err
	}
	defer tool.Close()
	// Looked at before the copy is made, so that a store or a journal that is new since can only make the answer look
	// older than it is.
	store, _ := inode(filepath.Join(record, rowsStore))
	names, _ := journals(filepath.Join(record, rowsStore))
	files, err := load(record)
	if err != nil {
		return nil, fmt.Errorf("copying the cluster's record: %w", err)
	}
	base := "/dev/shm"
	if _, err := os.Stat(base); err != nil {
		base = ""
	}
	dir, err := os.MkdirTemp(base, "warmscene-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	points, err := ask(ctx, tool, files, dir, ids)
	if err != nil {
		return nil, err
	}
	if len(names) > 0 {
		last := names[len(names)-1]
		for _, x := range files {
			if x.name == filepath.Join(rowsStore, filepath.Base(last.path)) {
				keep(record, store, last, x.data, points)
			}
		}
	}
	return points, nil
}

// file is one file of the record.
type file struct {
	name string
	data []byte
}

// load reads the record into memory, many pieces at a time: it is the largest thing a comparison waits for. The worker
// goes on writing it meanwhile and now and then replaces a file, so a file that is gone or has become shorter starts the
// reading over.
func load(record string) ([]*file, error) {
	for try := 0; ; try++ {
		files, err := loadOnce(record)
		if (!errors.Is(err, fs.ErrNotExist) && !errors.Is(err, io.EOF)) || try == 5 {
			return files, err
		}
	}
}

func loadOnce(record string) ([]*file, error) {
	const piece = 1 << 20
	var (
		out  []*file
		errs []error
		lock sync.Mutex
		wait sync.WaitGroup
		slot = make(chan struct{}, 16)
	)
	for _, part := range []string{"log", "state.rows"} {
		err := filepath.WalkDir(filepath.Join(record, part), func(path string, e fs.DirEntry, err error) error {
			if err != nil || !e.Type().IsRegular() {
				return err
			}
			name, err := filepath.Rel(record, path)
			if err != nil {
				return err
			}
			info, err := e.Info()
			if err != nil {
				return err
			}
			x := &file{name, make([]byte, info.Size())}
			out = append(out, x)
			wait.Go(func() {
				f, err := os.Open(path)
				var inner sync.WaitGroup
				failed := func(err error) {
					lock.Lock()
					errs = append(errs, err)
					lock.Unlock()
				}
				if err != nil {
					failed(err)
					return
				}
				defer f.Close()
				for at := 0; at < len(x.data); at += piece {
					inner.Go(func() {
						slot <- struct{}{}
						defer func() { <-slot }()
						if _, err := f.ReadAt(x.data[at:min(at+piece, len(x.data))], int64(at)); err != nil {
							failed(err)
						}
					})
				}
				inner.Wait()
			})
			return nil
		})
		if err != nil {
			wait.Wait()
			return nil, err
		}
	}
	wait.Wait()
	return out, errors.Join(errs...)
}

// ask writes the copy and lets the reader say what each point is made of.
func ask(ctx context.Context, tool *os.File, files []*file, dir string, ids []string) (map[string]*Point, error) {
	for _, x := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		path := filepath.Join(dir, x.name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, x.data, 0o600); err != nil {
			return nil, err
		}
	}
	cmd := exec.CommandContext(ctx, "/proc/self/fd/3", append([]string{dir}, ids...)...)
	cmd.ExtraFiles = []*os.File{tool}
	cmd.Env = []string{}
	var said bytes.Buffer
	cmd.Stderr = &said
	answer, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		why := strings.TrimSpace(said.String())
		if !strings.Contains(why, "the record has no") {
			why += "\nIf this worker runs another virtax, that is the reason: " + support.Err.Error()
		}
		return nil, fmt.Errorf("the cluster's record does not give what was asked: %s", why)
	}
	out := map[string]*Point{}
	lines := json.NewDecoder(bytes.NewReader(answer))
	for _, id := range ids {
		var p Point
		if err := lines.Decode(&p); err != nil {
			return nil, err
		}
		if err := p.check(id); err != nil {
			return nil, err
		}
		out[id] = &p
	}
	return out, nil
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
	for id, p := range points {
		if len(p.Memory) == 0 {
			return nil, fmt.Errorf("point %s has no memory", id)
		}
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
