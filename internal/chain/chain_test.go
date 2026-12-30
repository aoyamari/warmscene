package chain

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// point makes a point from its chains, written as "memory layers | disk layers".
func point(chains string) *Point {
	memory, disk, _ := strings.Cut(chains, "|")
	return &Point{
		Memory: []Region{{At: 0, Size: 512 << 20, Layers: strings.Fields(memory)}},
		Disks:  []Disk{{Name: "root", Size: 1 << 30, Layers: strings.Fields(disk)}},
	}
}

func TestOrder(t *testing.T) {
	points := map[string]*Point{
		"late":  point("a b c d | x y z"),
		"early": point("a | x"),
		"mid":   point("a b | x"), // nothing was written to the disk
	}
	got, err := Order(points)
	if err != nil || !slices.Equal(got, []string{"early", "mid", "late"}) {
		t.Fatal(got, err)
	}
}

func TestOrderRefuses(t *testing.T) {
	base := func() *Point { return point("a b | x y") }
	bigger := point("a b c | x y")
	bigger.Memory[0].Size *= 2
	moved := point("a b c | x y")
	moved.Memory[0].At = 1 << 32
	renamed := point("a b c | x y")
	renamed.Disks[0].Name = "data"
	more := point("a b c | x y")
	more.Disks = append(more.Disks, Disk{Name: "data"})
	for name, other := range map[string]*Point{
		"the same memory twice":            point("a b | x y z"),
		"a fork's own branch":              point("a c d | x y"),
		"layers in another order":          point("b a c | x y"),
		"layers that were joined":          point("ab c d | x y"),
		"a disk that went back":            point("a b c | x"),
		"a disk of another branch":         point("a b c | x z w"),
		"memory of another size":           bigger,
		"memory at another place":          moved,
		"another disk":                     renamed,
		"another number of disks":          more,
		"a machine with nothing in common": point("p q r | s t"),
	} {
		if got, err := Order(map[string]*Point{"one": base(), "two": other}); !errors.Is(err, ErrOrder) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

func TestOrderRefusesNoMemory(t *testing.T) {
	none := func() *Point { return &Point{Disks: point("a | x").Disks} }
	for name, points := range map[string]map[string]*Point{
		"one point":       {"one": none()},
		"one of two":      {"one": none(), "two": point("a | x")},
		"none of the two": {"one": none(), "two": none()},
	} {
		if got, err := Order(points); err == nil || !strings.Contains(err.Error(), "has no memory") {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

func TestReadRefusesAnEmptyRecord(t *testing.T) {
	if _, err := Read(t.Context(), t.TempDir(), []string{"point"}); err == nil {
		t.Error("read a point from nothing")
	}
}

func TestLoad(t *testing.T) {
	record := t.TempDir()
	want := map[string][]byte{"log/0": bytes.Repeat([]byte("log"), 1<<20), "log/1": {}, "state.rows/keep/rows": []byte("rows"), "other": []byte("not part of it")}
	for name, b := range want {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(record, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(record, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := load(record)
	if err != nil || len(files) != 3 {
		t.Fatalf("%d files, %v", len(files), err)
	}
	for _, x := range files {
		if !bytes.Equal(x.data, want[x.name]) {
			t.Errorf("%s has %d other bytes", x.name, len(x.data))
		}
	}
	if _, err := load(t.TempDir()); err == nil {
		t.Error("loaded a record that is not there")
	}
}

func TestReadStopped(t *testing.T) {
	record := t.TempDir()
	for _, part := range []string{"log", "state.rows"} {
		if err := os.Mkdir(filepath.Join(record, part), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, err := Read(ctx, record, []string{"point"}); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}
