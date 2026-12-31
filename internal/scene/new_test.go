package scene

import (
	"slices"
	"testing"

	"github.com/aoyamari/warmscene/internal/ext4test"
	"github.com/aoyamari/warmscene/internal/guest"
)

// withoutNew is the older disk of a machine in which /new was made after the older point.
func withoutNew() []byte {
	b := ext4test.Tiny()
	clear(b[5*ext4test.BlockSize+11*128:][:128])            // inode 12
	b[7*ext4test.BlockSize+24+4] = ext4test.BlockSize & 255 // the entry of /old goes to the end of the block
	b[7*ext4test.BlockSize+24+4] -= 24
	b[7*ext4test.BlockSize+24+5] = (ext4test.BlockSize - 24) >> 8
	return b
}

// A file is new only if the older point is known not to have had it. Where that cannot be known, it changed.
func TestNewOnlyIfItIsKnown(t *testing.T) {
	broken := func(b []byte) []byte {
		b = slices.Clone(b)
		b[1024+0x38] = 0
		return b
	}
	tiny, before := ext4test.Tiny(), withoutNew()
	kernel := &guest.Kernel{}
	disk := func(path string, number uint64) *guest.Cached {
		return &guest.Cached{Path: path, Placed: true, Device: "vda", Filesystem: "ext4", Dirty: true, Number: number}
	}
	written := disk("/new", 12)
	written.Dirty = false
	memory := func(filesystem string) *guest.Cached {
		return &guest.Cached{Path: "/dev/shm/x", Filesystem: filesystem, Device: filesystem, Deleted: true}
	}
	for name, c := range map[string]struct {
		before, after []byte
		older         *guest.Kernel
		now           *guest.Cached
		was           *guest.Cached
		had           bool
		status        string
		onlyMemory    bool
	}{
		"in the memory of the later point only":                     {tiny, tiny, kernel, disk("/late", 14), nil, false, "new", true},
		"in the memory of both":                                     {tiny, tiny, kernel, disk("/late", 14), nil, true, "changed", true},
		"in the memory of both, the older disk not read":            {broken(tiny), tiny, kernel, disk("/late", 14), nil, true, "changed", true},
		"in one page of both, the older disk not read":              {broken(tiny), tiny, kernel, disk("/late", 14), disk("/late", 14), false, "changed", true},
		"in the memory of the later, the older disk not read":       {broken(tiny), tiny, kernel, disk("/late", 14), nil, false, "changed", true},
		"in the memory of the later, the older kernel unknown":      {tiny, tiny, nil, disk("/late", 14), nil, false, "changed", true},
		"in the memory of the later, its disk not read":             {tiny, broken(tiny), kernel, disk("/late", 14), nil, false, "new", false},
		"a number the older disk had":                               {tiny, tiny, kernel, disk("/late", 12), nil, false, "changed", true},
		"a name the older disk had":                                 {tiny, before, kernel, disk("/new", 14), nil, false, "changed", true},
		"on the later disk only":                                    {before, tiny, kernel, disk("/new", 12), nil, false, "new", false},
		"on the later disk only, and in the memory of both":         {before, tiny, kernel, disk("/new", 12), nil, true, "changed", false},
		"on the later disk only, the older kernel unknown":          {before, tiny, nil, disk("/new", 12), nil, false, "changed", false},
		"on the later disk only, written, the older kernel unknown": {before, tiny, nil, written, nil, false, "changed", false},
		"on the later disk only, written":                           {before, tiny, kernel, written, nil, false, "new", false},
		"on the later disk only, and in one page of both":           {before, tiny, kernel, disk("/new", 12), disk("/new", 12), false, "changed", false},
		"on the later disk only, the older disk not read":           {broken(before), tiny, kernel, disk("/new", 12), nil, false, "changed", false},
		"on both disks":                                    {tiny, tiny, kernel, disk("/new", 12), nil, false, "changed", false},
		"a filesystem in memory":                           {tiny, tiny, kernel, memory("tmpfs"), nil, false, "new", true},
		"a filesystem in memory, there before":             {tiny, tiny, kernel, memory("tmpfs"), nil, true, "changed", true},
		"a filesystem in memory, the same page before":     {tiny, tiny, kernel, memory("tmpfs"), memory("tmpfs"), false, "changed", true},
		"a filesystem in memory, the older kernel unknown": {tiny, tiny, nil, memory("tmpfs"), nil, false, "changed", true},
		"a filesystem on something else":                   {tiny, tiny, kernel, memory("xfs"), nil, false, "changed", false},
	} {
		t.Run(name, func(t *testing.T) {
			d, err := Compare(machine(t, c.before, c.after), "A", "B")
			if err != nil {
				t.Fatal(err)
			}
			d.A.Kernel, d.B.Kernel = c.older, kernel
			p := &d.Pages[0]
			p.Now, p.Was, p.Had = guest.Page{Kind: guest.KindFile, File: c.now}, guest.Page{Kind: guest.KindFile, File: c.was}, c.had
			s := Summarize(d, nil)
			if r := s.PageRows[0]; r.Status != c.status || r.OnlyMemory != c.onlyMemory || r.Pages != 1 {
				t.Errorf("%s, only in memory: %v, %d pages", r.Status, r.OnlyMemory, r.Pages)
			}
			if s.Pages != 1 || len(s.PageRows) != 1 {
				t.Errorf("%d pages, %d of them with a row", s.Pages, len(s.PageRows))
			}

			// Another page of the same file that says nothing against it leaves the row as it is, whichever comes first.
			// One that the older point had makes the file one that changed.
			for _, had := range []bool{c.had, true} {
				for _, first := range []bool{false, true} {
					more := *p
					more.Had, more.Was = had, guest.Page{}
					d.Pages = []Page{*p, more}
					if first {
						slices.Reverse(d.Pages)
					}
					want := c.status
					if had {
						want = "changed"
					}
					if r := Summarize(d, nil).PageRows[0]; r.Status != want || r.Pages != 2 {
						t.Errorf("with one more page, had %v: %s, %d pages", had, r.Status, r.Pages)
					}
				}
			}
		})
	}
}

// A file that only the later disk has may have been in memory at the older point. If a kernel is not known, nobody can
// tell, and it makes no difference whether a page of the file is among the changed ones.
func TestNewOnDiskOnlyIfItIsKnown(t *testing.T) {
	before, after := withoutNew(), ext4test.Tiny()
	kernel := &guest.Kernel{}
	for name, c := range map[string]struct {
		older, later *guest.Kernel
		status       string
	}{
		"both kernels known":       {kernel, kernel, "new"},
		"the older kernel unknown": {nil, kernel, "changed"},
		"the later kernel unknown": {kernel, nil, "changed"},
		"both kernels unknown":     {nil, nil, "changed"},
	} {
		d, err := Compare(machine(t, before, after), "A", "B")
		if err != nil {
			t.Fatal(err)
		}
		d.A.Kernel, d.B.Kernel = c.older, c.later
		if r := find(t, Summarize(d, nil), "/new"); r.Status != c.status || r.Pages != 0 {
			t.Errorf("%s: %+v", name, r)
		}
		// What the older disk had, and the later one has not, was there.
		if d, err = Compare(machine(t, after, before), "A", "B"); err != nil {
			t.Fatal(err)
		}
		d.A.Kernel, d.B.Kernel = c.older, c.later
		if r := find(t, Summarize(d, nil), "/new"); r.Status != "removed" {
			t.Errorf("%s, and the file went: %+v", name, r)
		}
	}
}
