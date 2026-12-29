package chain

import (
	"errors"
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

func TestReadRefusesAnEmptyRecord(t *testing.T) {
	if _, err := Read(t.TempDir(), []string{"point"}); err == nil {
		t.Error("read a point from nothing")
	}
}
