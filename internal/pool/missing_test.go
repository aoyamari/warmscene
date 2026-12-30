package pool

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/aoyamari/warmscene/internal/pooltest"
)

// TestEveryPlaceMissing takes away each place that was known, one at a time. The answer must be the same, or an error:
// never another answer.
func TestEveryPlaceMissing(t *testing.T) {
	const pages = 16384
	m := pooltest.New(t)
	var many, some []pooltest.Page
	for i := range uint64(room / PageSize) { // as many pages as a segment has room for, and an index before them
		many = append(many, full(i, byte(1+i%250)))
	}
	for i := uint64(0); i < pages; i += 97 {
		some = append(some, full(i, byte(3+i%250)))
	}
	m.Memory("low", many...)
	m.Memory("high", some...)
	m.Disk("boot", many[:900]...)
	m.Disk("written", some...)
	m.Disk("zeroed", full(5, 0), full(700, 0))
	names := []string{"low", "high"}
	disks := []string{"boot", "written", "zeroed"}
	layers := []Layer{{Memory, "low"}, {Memory, "high"}, {Disk, "boot"}, {Disk, "written"}, {Disk, "zeroed"}}

	all, err := Open(m.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer all.Close()
	type spot struct {
		what string
		at   int64
	}
	var spots []spot
	var places []int64
	for key, list := range all.segments {
		for _, s := range list {
			spots = append(spots, spot{fmt.Sprintf("%s, kind %d, segment %d", key.layer, key.kind, s.ordinal), s.at})
			places = append(places, s.at)
		}
	}
	compare := func(places []int64) (string, error) {
		p, err := OpenAt(m.Path, places, layers)
		if err != nil {
			return "", err
		}
		defer p.Close()
		var said string
		for _, x := range []struct {
			open       func(uint64, []string) (*Space, error)
			all, first []string
		}{
			{func(size uint64, names []string) (*Space, error) { return p.Memory(0, size, names) }, names, names[:1]},
			{func(size uint64, names []string) (*Space, error) { return p.Disk("root", size, names) }, disks, disks[:1]},
		} {
			a, err := x.open(pages*PageSize, x.first)
			if err != nil {
				return "", err
			}
			b, err := x.open(pages*PageSize, x.all)
			if err != nil {
				return "", err
			}
			changes, _, err := Diff(a, b)
			if err != nil {
				return "", err
			}
			said += fmt.Sprintln(len(changes), changes)
		}
		return said, nil
	}
	want, err := compare(places)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range spots {
		t.Run(s.what, func(t *testing.T) {
			got, err := compare(slices.DeleteFunc(slices.Clone(places), func(at int64) bool { return at == s.at }))
			if err != nil && !errors.Is(err, ErrCorrupt) {
				t.Error(err)
			}
			if err == nil && got != want {
				t.Error("another answer")
			}
		})
	}
}
