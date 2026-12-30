package scene

import (
	"encoding/hex"

	"github.com/aoyamari/warmscene/internal/pool"
)

// Changes is a diff as it is written to a file: every page and block that changed, its SHA-256 before and after, and
// what it was. The hashes can be checked by anyone who has the points. The names are what Warmscene read in the
// guest's own structures.
type Changes struct {
	From    string         `json:"from"` // the older point
	To      string         `json:"to"`
	Kernel  []string       `json:"kernel"`            // which known kernel each of the two points has
	Unnamed []string       `json:"unnamed,omitempty"` // why pages or blocks have no names
	Pages   []PageChange   `json:"pages"`
	Disks   []DiskChanges  `json:"disks"`
	Stages  []Stage        `json:"stages,omitempty"`
	Work    *pool.Compared `json:"work,omitempty"`
	Summary *Summary       `json:"summary,omitempty"`
}

// PageChange is one 4 KiB page of memory.
type PageChange struct {
	At       uint64        `json:"at"`      // its place in the machine's memory as the point keeps it
	Address  uint64        `json:"address"` // where the guest sees it
	Before   string        `json:"before"`
	After    string        `json:"after"`
	Now      string        `json:"now,omitempty"` // what kind of page it was at the newer point
	Name     string        `json:"name,omitempty"`
	Mappings []MappedAt    `json:"mappings,omitempty"`
	File     *CachedChange `json:"file,omitempty"`
	Was      string        `json:"was,omitempty"` // what kind it was at the older point
	WasOf    []MappedAt    `json:"wasOf,omitempty"`
}

// MappedAt is a process that had a page in its address space.
type MappedAt struct {
	PID     int    `json:"pid"`
	Process string `json:"process"`
	Address uint64 `json:"address"`
}

// CachedChange is the file a page in memory belongs to.
type CachedChange struct {
	Path       string `json:"path"`
	Filesystem string `json:"filesystem"`
	Device     string `json:"device,omitempty"`
	Block      uint64 `json:"block"` // which 4 KiB of the file
	Deleted    bool   `json:"deleted,omitempty"`
	Unwritten  bool   `json:"unwritten,omitempty"` // newer than the disk
}

// DiskChanges is what changed on one disk.
type DiskChanges struct {
	Name   string        `json:"name"`
	Mount  string        `json:"mount,omitempty"`
	Blocks []BlockChange `json:"blocks"`
}

// BlockChange is one 4 KiB block of a disk.
type BlockChange struct {
	At     uint64    `json:"at"`
	Before string    `json:"before"`
	After  string    `json:"after"`
	Now    []OwnerOf `json:"now,omitempty"`
}

// OwnerOf is what a block belongs to in the filesystem.
type OwnerOf struct {
	Kind  string   `json:"kind"`
	Inode uint32   `json:"inode,omitempty"`
	Paths []string `json:"paths,omitempty"` // from the root of the filesystem
	Block uint64   `json:"block"`           // which 4 KiB of the file
}

// Record gives a diff in the form it is written in.
func Record(d *Diff) *Changes {
	out := &Changes{From: d.A.ID, To: d.B.ID, Pages: []PageChange{}, Disks: []DiskChanges{}}
	for _, m := range []*Moment{d.A, d.B} {
		build := ""
		if m.Kernel != nil {
			build = m.Kernel.Build
		} else {
			out.Unnamed = append(out.Unnamed, m.ID+": pages: "+m.KernelReason)
		}
		out.Kernel = append(out.Kernel, build)
		for _, x := range m.Disks {
			if x.FS == nil {
				out.Unnamed = append(out.Unnamed, m.ID+": blocks of disk "+x.Name+": "+x.Reason)
			}
		}
	}
	for _, p := range d.Pages {
		x := PageChange{At: p.At, Address: p.Address, Before: hex.EncodeToString(p.Before[:]), After: hex.EncodeToString(p.After[:]), Now: string(p.Now.Kind), Name: p.Now.Name, Was: string(p.Was.Kind)}
		for _, m := range p.Now.Mappings {
			x.Mappings = append(x.Mappings, MappedAt{m.Process.PID, m.Process.Name, m.Address})
		}
		if p.Was.File == nil {
			for _, m := range p.Was.Mappings {
				x.WasOf = append(x.WasOf, MappedAt{m.Process.PID, m.Process.Name, m.Address})
			}
		}
		if f := p.Now.File; f != nil {
			x.File = &CachedChange{Path: f.Path, Filesystem: f.Filesystem, Device: f.Device, Block: f.Block, Deleted: f.Deleted, Unwritten: f.Dirty}
		}
		out.Pages = append(out.Pages, x)
	}
	for _, dd := range d.Disks {
		disk := DiskChanges{Name: dd.Name, Mount: dd.Mount, Blocks: []BlockChange{}}
		for _, b := range dd.Blocks {
			x := BlockChange{At: b.At, Before: hex.EncodeToString(b.Before[:]), After: hex.EncodeToString(b.After[:])}
			for _, o := range b.Now {
				y := OwnerOf{Kind: o.Kind.String(), Block: o.Block}
				if o.Inode != nil {
					y.Inode, y.Paths = o.Inode.Number, o.Inode.Paths
				}
				x.Now = append(x.Now, y)
			}
			disk.Blocks = append(disk.Blocks, x)
		}
		out.Disks = append(out.Disks, disk)
	}
	return out
}
