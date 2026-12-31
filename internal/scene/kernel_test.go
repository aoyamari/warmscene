package scene

import (
	"errors"
	"testing"

	"github.com/aoyamari/warmscene/internal/ext4test"
	"github.com/aoyamari/warmscene/internal/guest"
	"github.com/aoyamari/warmscene/internal/guesttest"
	"github.com/aoyamari/warmscene/internal/pool"
)

// running is a machine at two moments that runs a kernel this program knows. Between them nothing changed but a page
// of its process.
func running(t *testing.T) (*two, *guesttest.Machine) {
	t.Helper()
	g, w := guesttest.New(t, false), machine(t, ext4test.Tiny(), ext4test.Tiny())
	w.layer(t, "memory a", g.Memory)
	g.Memory[g.Maps[1].Physical*pool.PageSize] = 1
	w.layer(t, "memory b", g.Memory)
	for id, p := range w.points {
		p.Memory[0].Size, w.states[id] = uint64(len(g.Memory)), g.State
	}
	return w, g
}

func mapped(k *guest.Kernel) (out []guesttest.Map) {
	k.EachMapping(func(p *guest.Process, address, page uint64) {
		if p.PID == guesttest.PID && p.Name == guesttest.Name {
			out = append(out, guesttest.Map{Virtual: address / pool.PageSize, Physical: page})
		}
	})
	return out
}

// Memory can turn out to be unreadable when the kernel is known already, and only the disks are left to be asked about.
// That is still an error, and there is no kernel then.
func TestFailsAtTheLast(t *testing.T) {
	w, g := running(t)
	for _, id := range []string{"A", "B"} {
		k, store, err := Kernel(w, id)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if got := mapped(k); len(got) != 3 || got[0] != g.Maps[0] || got[2] != g.Maps[2] || k.Mounts()["vda"] != "/disk" {
			t.Errorf("%s: %v, %v", id, got, k.Mounts())
		}
		store.Close()
	}
	d, err := Compare(w, "A", "B")
	if err != nil || d.A.Kernel == nil || d.B.Kernel == nil || d.B.Disks[0].Mount != "/disk" {
		t.Fatalf("%+v, %v", d, err)
	}
	if s := Summarize(d, nil); len(s.PageRows) != 1 || s.PageRows[0].Name != guesttest.Name {
		t.Errorf("%+v", s.Rows)
	}

	w.broken = int64(g.Super * pool.PageSize)
	_, store, err := w.Points([]string{"A"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	memory, err := store.Memory(0, uint64(len(g.Memory)), w.points["A"].Memory[0].Layers)
	if err != nil {
		t.Fatal(err)
	}
	k, err := guest.Open([]guest.Region{{Size: memory.Size, ReaderAt: memory}}, g.State)
	if err != nil || k.Failed() != nil || len(mapped(k)) != 3 {
		t.Fatalf("this is to fail later: %v", err)
	}
	if k.Mounts(); !errors.Is(k.Failed(), errBroken) {
		t.Fatalf("this is to fail now: %v", k.Failed())
	}

	for _, id := range []string{"A", "B"} {
		if k, store, err := Kernel(w, id); !errors.Is(err, errBroken) || k != nil || store != nil {
			t.Errorf("%s: gave a kernel, %v", id, err)
		}
	}
	if d, err := Compare(w, "A", "B"); !errors.Is(err, errBroken) || d != nil {
		t.Errorf("compared them: %v", err)
	}
}
