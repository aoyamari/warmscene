package scene

import (
	"fmt"
	"slices"

	"github.com/aoyamari/warmscene/internal/guest"
	"github.com/aoyamari/warmscene/internal/pool"
)

// Left says what became of the memory of a process that ended between the two points. A page that keeps its bytes is no
// change, so nothing else in a diff shows that a program's memory is still there after the program is gone.
//
// Pages of files are not counted: they were never only the process's. Addresses are the guest's physical ones.
type Left struct {
	Had         int            `json:"had"`             // pages of its own at the older point
	Whole       []uint64       `json:"whole"`           // nobody has them, and every byte is as it was
	Overwritten []uint64       `json:"overwritten"`     // nobody has them, and their bytes are others
	Taken       map[string]int `json:"taken,omitempty"` // who has the rest
}

// ended gives the processes that were there at the older point and are not any more, by their keys. One that has ended
// and waits for its parent to notice has no memory, so it counts.
func (d *Diff) ended() map[string]*guest.Process {
	out := map[string]*guest.Process{}
	if d.A.Kernel == nil || d.B.Kernel == nil {
		return out
	}
	for _, p := range d.A.Kernel.Processes {
		if !p.Kernel && !p.Exited {
			out[p.Key()] = p
		}
	}
	for _, p := range d.B.Kernel.Processes {
		if !p.Exited {
			delete(out, p.Key())
		}
	}
	return out
}

// follow finds what became of the memory of the processes that ended. It needs the pages that changed.
func (d *Diff) follow() {
	ended := d.ended()
	if len(ended) == 0 {
		return
	}
	pages := map[string][]uint64{}
	d.A.Kernel.EachMapping(func(p *guest.Process, _, page uint64) {
		if key := p.Key(); ended[key] != nil {
			pages[key] = append(pages[key], page)
		}
	})
	changed := make(map[uint64]bool, len(d.Pages))
	for _, p := range d.Pages {
		changed[p.Address] = true
	}
	d.Left = map[string]*Left{}
	for key := range ended {
		d.Left[key] = fate(pages[key], changed, d.A.Kernel.What, d.B.Kernel.What)
	}
}

// fate sorts pages, given by their numbers, by what was and what is on them. It counts each once.
func fate(pages []uint64, changed map[uint64]bool, was, now func(uint64) guest.Page) *Left {
	out := &Left{Whole: []uint64{}, Overwritten: []uint64{}, Taken: map[string]int{}}
	slices.Sort(pages)
	for _, page := range slices.Compact(pages) {
		if was(page).Kind != guest.KindProcess {
			continue
		}
		out.Had++
		at := page * pool.PageSize
		switch now := now(page); {
		case now.Kind != guest.KindFree && now.Kind != guest.KindLeft:
			out.Taken[holder(now)]++
		case changed[at]:
			out.Overwritten = append(out.Overwritten, at)
		default:
			out.Whole = append(out.Whole, at)
		}
	}
	return out
}

// holder says in a few words who has a page.
func holder(p guest.Page) string {
	owner := p.Process
	if p.Kind == guest.KindProcess {
		owner = p.Mappings[0].Process
	}
	switch {
	case p.Kind == guest.KindFile:
		return "files in memory"
	case owner == nil || owner.Kernel:
		return "the kernel"
	}
	return fmt.Sprintf("%s/%d", owner.Name, owner.PID)
}
