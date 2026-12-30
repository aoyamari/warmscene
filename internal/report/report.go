// Package report draws sealed evidence as one web page: a map of the machine's memory at every moment, with each page
// that changed in its place, and what it belonged to. The page is one file. It asks nothing of any network.
//
// What it shows was read out of a machine an intruder may have had, so no name in it is ever treated as part of the page.
package report

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/aoyamari/warmscene/internal/evidence"
	"github.com/aoyamari/warmscene/internal/pool"
	"github.com/aoyamari/warmscene/internal/scene"
)

var (
	//go:embed page.html
	frame string
	//go:embed page.css
	style string
	//go:embed page.js
	script string
	//go:embed fonts/B612-Regular.woff2
	regular []byte
	//go:embed fonts/B612-Bold.woff2
	bold []byte
	//go:embed fonts/B612Mono-Regular.woff2
	mono []byte
)

// Step is what changed from one moment to the next.
type Step struct {
	From, To string // labels of the points
	Diff     *scene.Diff
	Summary  *scene.Summary
}

type page struct {
	Machine string   `json:"machine"`
	Why     string   `json:"why"`
	Sealed  string   `json:"sealed"`
	Seal    string   `json:"seal"`
	Quiet   []string `json:"quiet"` // labels of the two points between which nothing happened
	Memory  uint64   `json:"memory"`
	Points  []point  `json:"points"`
	Disks   []disk   `json:"disks"`
	Steps   []step   `json:"steps"`
}

type point struct {
	Label    string `json:"label"`
	ID       string `json:"id"`
	Captured string `json:"captured"`
}

type disk struct {
	Name  string `json:"name"`
	Mount string `json:"mount"`
	Size  uint64 `json:"size"`
}

type step struct {
	From    string   `json:"from"`
	To      string   `json:"to"`
	Pages   int      `json:"pages"`
	Blocks  int      `json:"blocks"`
	Unnamed []string `json:"unnamed"`
	Rows    []row    `json:"rows"`
	Memory  places   `json:"memory"`
	Disks   []places `json:"disks"`
}

type row struct {
	*scene.Row
	Key  string `json:"key"`
	Left *left  `json:"left,omitempty"`
}

// left is what became of the memory of a program that ended, with its pages by number.
type left struct {
	Had         int            `json:"had"`
	Whole       numbers        `json:"whole"`
	Overwritten numbers        `json:"overwritten"`
	Taken       map[string]int `json:"taken"`
}

// places says of every page or block that changed which one it is, and which row it belongs to.
type places struct {
	At  numbers `json:"at"`
	Row numbers `json:"row"`
}

// numbers are written as little-endian 32-bit numbers in base64: there are tens of thousands.
type numbers []uint32

func (n numbers) MarshalJSON() ([]byte, error) {
	b := make([]byte, 0, 4*len(n))
	for _, x := range n {
		b = binary.LittleEndian.AppendUint32(b, x)
	}
	return json.Marshal(base64.StdEncoding.EncodeToString(b))
}

// Write writes the page. The steps are in the order of time, and quiet names two points or none.
func Write(w io.Writer, m *evidence.Manifest, seal string, quiet []string, steps []Step) error {
	p := page{Machine: m.Machine, Why: m.Why, Sealed: m.Sealed, Seal: seal, Quiet: append([]string{}, quiet...)}
	for _, x := range m.Points {
		p.Points = append(p.Points, point{x.Label, x.ID, x.Captured})
	}
	if len(steps) == 0 || len(m.Points) == 0 {
		return fmt.Errorf("the evidence has one moment only, so there is nothing to compare")
	}
	last := m.Points[len(m.Points)-1]
	for _, r := range last.Memory {
		p.Memory = max(p.Memory, r.At+r.Size)
	}
	for i, d := range last.Disks {
		p.Disks = append(p.Disks, disk{d.Name, steps[len(steps)-1].Diff.Disks[i].Mount, d.Size})
	}
	for _, s := range steps {
		p.Steps = append(p.Steps, s.drawn())
	}
	data, err := json.Marshal(p) // which writes <, > and & as \u003c and so on
	if err != nil {
		return err
	}
	look := strings.NewReplacer("REGULAR", encoded(regular), "BOLD", encoded(bold), "MONO", encoded(mono)).Replace(style)
	_, err = strings.NewReplacer("{{style-hash}}", hash(look), "{{script-hash}}", hash(script), "{{style}}", look, "{{script}}", script, "{{data}}", string(data)).WriteString(w, frame)
	return err
}

func (s Step) drawn() step {
	out := step{From: s.From, To: s.To, Pages: s.Summary.Pages, Blocks: s.Summary.Blocks, Unnamed: scene.Record(&scene.Diff{A: s.Diff.A, B: s.Diff.B}).Unnamed}
	index := map[*scene.Row]uint32{}
	for i, r := range s.Summary.Rows {
		index[r] = uint32(i)
		x := row{Row: r, Key: r.Key()}
		if l := r.Left; l != nil {
			x.Left = &left{Had: l.Had, Taken: l.Taken, Whole: s.kept(l.Whole), Overwritten: s.kept(l.Overwritten)}
		}
		out.Rows = append(out.Rows, x)
	}
	for i, p := range s.Diff.Pages {
		out.Memory.add(p.At, index[s.Summary.PageRows[i]])
	}
	for i, d := range s.Diff.Disks {
		var where places
		for j, b := range d.Blocks {
			where.add(b.At, index[s.Summary.BlockRows[i][j]])
		}
		out.Disks = append(out.Disks, where)
	}
	return out
}

func (p *places) add(at uint64, row uint32) {
	p.At, p.Row = append(p.At, uint32(at/pool.PageSize)), append(p.Row, row)
}

// kept turns the guest's addresses into numbers of pages in the machine's memory as the points keep it.
func (s Step) kept(addresses []uint64) numbers {
	var out numbers
	for _, a := range addresses {
		if at, ok := s.Diff.A.Kernel.Kept(a); ok {
			out = append(out, uint32(at/pool.PageSize))
		}
	}
	return out
}

func encoded(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return encoded(h[:])
}
