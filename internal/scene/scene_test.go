package scene

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/aoyamari/warmscene/internal/ext4"
	"github.com/aoyamari/warmscene/internal/guest"
	"github.com/aoyamari/warmscene/internal/pool"
)

// changed gives n changed pages that belong to a process.
func changed(p *guest.Process, n int) []Page {
	out := make([]Page, n)
	for i := range out {
		out[i].Now = guest.Page{Kind: guest.KindTable, Process: p}
	}
	return out
}

func between(before, after []*guest.Process, pages ...[]Page) *Diff {
	d := &Diff{A: &Moment{Kernel: &guest.Kernel{Processes: before}}, B: &Moment{Kernel: &guest.Kernel{Processes: after}}}
	for _, p := range pages {
		d.Pages = append(d.Pages, p...)
	}
	return d
}

func TestGone(t *testing.T) {
	ran := &guest.Process{PID: 7, Name: "ran", Started: 5}
	left := []Page{{Now: guest.Page{Kind: guest.KindFree}}, {Now: guest.Page{Kind: guest.KindFree}, Was: guest.Page{Kind: guest.KindProcess, Mappings: []guest.Mapping{{Process: ran}}}}, {Now: guest.Page{Kind: guest.KindLeft}}}
	d := between([]*guest.Process{ran}, nil, left)
	s := Summarize(d, nil)
	if r := find(t, s, "free memory that something wrote and gave back"); r.Pages != 2 || r.Before["ran/7"] != 1 || r.Background {
		t.Errorf("%+v", r)
	}
	if r := find(t, s, "memory a process let go of, not free yet"); r.Pages != 1 || r.Background {
		t.Errorf("%+v", r)
	}
	if r := find(t, Summarize(d, QuietOf(d)), "free memory that something wrote and gave back"); !r.Background {
		t.Errorf("as much as when nothing happens, and it is news: %+v", r)
	}
}

func find(t *testing.T, s *Summary, name string) *Row {
	t.Helper()
	for _, r := range s.Rows {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no row for %s", name)
	return nil
}

func TestBackground(t *testing.T) {
	process := func(pid int, name string, started uint64, sockets ...guest.Socket) *guest.Process {
		return &guest.Process{PID: pid, KernelPID: pid, Name: name, Started: started, Sockets: sockets}
	}
	busy, still, gone, worker := process(1, "busy", 1), process(2, "still", 2), process(3, "gone", 3), &guest.Process{PID: 9, Name: "kworker", Kernel: true}
	quiet := QuietOf(between([]*guest.Process{busy, still}, []*guest.Process{busy, still}, changed(busy, 40)))

	talks := process(1, "busy", 1, guest.Socket{Family: "tcp", Type: "stream", Local: "127.0.0.1:4444", State: "listening"})
	stranger := process(3, "stranger", 77) // the number of the process that ended
	d := between([]*guest.Process{busy, still, gone, worker}, []*guest.Process{busy, still, stranger, worker},
		changed(busy, 60), changed(still, 1), changed(stranger, 2), changed(worker, 5), make([]Page, 7))
	s := Summarize(d, quiet)

	if r := find(t, s, "busy"); !r.Background || r.Pages != 60 || r.Usual != 40 {
		t.Errorf("a busy process that did what it always does: %+v", r)
	}
	if r := find(t, s, "still"); r.Background {
		t.Errorf("a process that never changes, and now did: %+v", r)
	}
	if r := find(t, s, "gone"); r.Background || r.Status != "ended" {
		t.Errorf("%+v", r)
	}
	if r := find(t, s, "stranger"); r.Background || r.Status != "new" || r.Pages != 2 {
		t.Errorf("a new process with an old number: %+v", r)
	}
	total := 0
	for _, r := range s.Rows {
		total += r.Pages
	}
	if total != len(d.Pages) || s.Pages != len(d.Pages) {
		t.Errorf("%d pages changed, the rows have %d", len(d.Pages), total)
	}

	s = Summarize(between([]*guest.Process{busy}, []*guest.Process{busy}, changed(busy, 81)), quiet)
	if find(t, s, "busy").Background {
		t.Error("twice as much as usual is still background")
	}
	s = Summarize(between([]*guest.Process{busy}, []*guest.Process{talks}, changed(talks, 3)), quiet)
	if r := find(t, s, "busy"); r.Background || len(r.Sockets) != 1 {
		t.Errorf("a new socket went to the background: %+v", r)
	}
	s = Summarize(between([]*guest.Process{busy}, []*guest.Process{busy}, changed(busy, 1)), nil)
	if find(t, s, "busy").Background {
		t.Error("without a baseline nothing a process did is background")
	}
}

func TestNameOnDisk(t *testing.T) {
	disk := &ext4.Inode{Number: 12, Mode: 0x81a4, Links: 2, Size: 700, Paths: []string{"/a", "/b"}}
	same := guest.Cached{Number: 12, Mode: 0x81a4, Links: 2, Size: 700}
	if got := nameOnDisk(&same, disk); got != "/a" {
		t.Errorf("%q", got)
	}
	for what, change := range map[string]func(*guest.Cached){
		"grown":          func(c *guest.Cached) { c.Size++ },
		"another kind":   func(c *guest.Cached) { c.Mode = 0x41ed },
		"a name removed": func(c *guest.Cached) { c.Links-- },
	} {
		other := same
		change(&other)
		if got := nameOnDisk(&other, disk); got != "" {
			t.Errorf("%s: named %q", what, got)
		}
	}
	if nameOnDisk(&same, nil) != "" || nameOnDisk(&same, &ext4.Inode{Mode: same.Mode, Links: 2, Size: 700}) != "" {
		t.Error("named without a name")
	}
}

func TestFate(t *testing.T) {
	ran, parent := &guest.Process{PID: 7, Name: "ran"}, &guest.Process{PID: 1, Name: "parent"}
	of := func(p *guest.Process) guest.Page {
		return guest.Page{Kind: guest.KindProcess, Mappings: []guest.Mapping{{Process: p}}}
	}
	was := map[uint64]guest.Page{0: {Kind: guest.KindOwn}, 8: {Kind: guest.KindFile, Mappings: of(ran).Mappings}}
	now := map[uint64]guest.Page{
		1: {Kind: guest.KindFree}, 2: {Kind: guest.KindLeft}, 3: {Kind: guest.KindFree}, 4: of(parent), 5: {Kind: guest.KindFile},
		6: {Kind: guest.KindSlab}, 7: {Kind: guest.KindStack, Process: &guest.Process{Name: "kworker", Kernel: true}}, 9: {Kind: guest.KindTable, Process: parent},
	}
	left := fate([]uint64{9, 0, 1, 2, 3, 3, 4, 5, 6, 7, 8}, map[uint64]bool{3 * 4096: true, 4 * 4096: true}, func(n uint64) guest.Page {
		if p, ok := was[n]; ok {
			return p
		}
		return of(ran)
	}, func(n uint64) guest.Page { return now[n] })
	want := &Left{Had: 8, Whole: []uint64{1 * 4096, 2 * 4096}, Overwritten: []uint64{3 * 4096}, Taken: map[string]int{"parent/1": 2, "files in memory": 1, "the kernel": 2}}
	if !reflect.DeepEqual(left, want) {
		t.Errorf("%+v, want %+v", left, want)
	}
}

func TestEnded(t *testing.T) {
	process := func(pid int, exited bool) *guest.Process {
		return &guest.Process{PID: pid, KernelPID: pid, Name: "p", Exited: exited}
	}
	stays, ends, waits, old := process(1, false), process(2, false), process(3, false), process(4, true)
	d := between([]*guest.Process{stays, ends, waits, old, {KernelPID: 9, Kernel: true}}, []*guest.Process{stays, process(3, true)})
	d.Left = map[string]*Left{ends.Key(): {Had: 5}}
	got := map[int]string{}
	for _, r := range Summarize(d, nil).Rows {
		got[r.PID] = r.Status
		if (r.Left != nil) != (r.PID == 2) {
			t.Errorf("%+v", r)
		}
	}
	if !maps.Equal(got, map[int]string{2: "ended", 3: "ended"}) {
		t.Error(got)
	}
}

func TestSurely(t *testing.T) {
	bad, other := fmt.Errorf("a layer: %w", pool.ErrCorrupt), errors.New("no such point")
	for name, x := range map[string]struct {
		from   Source
		errs   []error
		whole  []bool
		result error
	}{
		"nothing wrong":        {Worker{}, []error{nil}, []bool{false}, nil},
		"old, and good now":    {Worker{}, []error{bad, nil}, []bool{false, true}, nil},
		"damaged for certain":  {Worker{}, []error{bad, bad}, []bool{false, true}, bad},
		"another error":        {Worker{}, []error{other}, []bool{false}, other},
		"damaged evidence":     {nil, []error{bad}, []bool{false}, bad},
		"read whole at first":  {Worker{whole: true}, []error{bad}, []bool{true}, bad},
		"another error, again": {Worker{}, []error{bad, other}, []bool{false, true}, other},
	} {
		var whole []bool
		_, err := Surely(x.from, func(from Source) (int, error) {
			w, _ := from.(Worker)
			whole = append(whole, w.whole)
			return 0, x.errs[len(whole)-1]
		})
		if err != x.result || !slices.Equal(whole, x.whole) {
			t.Errorf("%s: %v, tries %v", name, err, whole)
		}
	}
}
