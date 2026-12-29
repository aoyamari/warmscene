package ext4

import (
	"path"
	"sort"
)

// names walks every directory from the root, so that each inode gets all its names.
func (fs *FS) names() error {
	blocks := map[uint32][]span{}
	for _, s := range fs.owned {
		if s.kind == KindDirectory {
			blocks[s.inode.Number] = append(blocks[s.inode.Number], s)
		}
	}
	type dir struct {
		number uint32
		path   string
	}
	seen := map[uint32]bool{rootInode: true}
	queue := []dir{{rootInode, "/"}}
	if root := fs.inodes[rootInode]; root != nil {
		root.Paths = []string{"/"}
	}
	for len(queue) > 0 {
		at := queue[0]
		queue = queue[1:]
		for _, s := range blocks[at.number] {
			for i := range s.count {
				b, err := fs.block(s.start + i)
				if err != nil {
					return err
				}
				if err := entries(b, func(number uint32, name string) {
					child := fs.inodes[number]
					if child == nil || name == "." || name == ".." {
						return
					}
					full := path.Join(at.path, name)
					child.Paths = append(child.Paths, full)
					if child.Directory() && !seen[number] {
						seen[number] = true
						queue = append(queue, dir{number, full})
					}
				}); err != nil {
					return err
				}
			}
		}
	}
	for _, n := range fs.inodes {
		sort.Strings(n.Paths)
	}
	return nil
}

// entries reads the names in one block of a directory. The inner blocks of an indexed directory look like a block with
// one empty entry, so they need nothing of their own.
func entries(b []byte, do func(uint32, string)) error {
	for i := 0; i+8 <= len(b); {
		number, size, name := le.Uint32(b[i:]), int(le.Uint16(b[i+4:])), int(b[i+6])
		if size < 8 || size%4 != 0 || i+size > len(b) || name > size-8 {
			return unsupported("a broken directory")
		}
		if number != 0 && name > 0 {
			do(number, string(b[i+8:i+8+name]))
		}
		i += size
	}
	return nil
}

// Owner says what a block is, at the moment of the capture.
type Owner struct {
	Kind      Kind
	Inode     *Inode // nil for the filesystem's own blocks and for free ones
	Block     uint64 // which block of the file, counted from 0
	Unwritten bool   // reserved for the file but never written
}

// Owners says what the bytes [at, at+n) of the disk are. Blocks can be smaller than 4 KiB, so there can be several.
func (fs *FS) Owners(at, n uint64) []Owner {
	var out []Owner
	for b := at / fs.BlockSize; b*fs.BlockSize < at+n; b++ {
		if o := fs.owner(b); len(out) == 0 || out[len(out)-1] != o {
			out = append(out, o)
		}
	}
	return out
}

func (fs *FS) owner(b uint64) Owner {
	if b >= fs.Blocks {
		return Owner{}
	}
	if x := fs.shared[b]; x != nil {
		return Owner{Kind: KindAttributes, Inode: x[0]}
	}
	i := sort.Search(len(fs.owned), func(i int) bool { return fs.owned[i].start > b }) - 1
	if i >= 0 {
		s := fs.owned[i]
		if b < s.start+s.count {
			o := Owner{Kind: s.kind, Inode: s.inode, Unwritten: s.unwritten}
			if s.kind == KindData || s.kind == KindDirectory || s.kind == KindJournal {
				o.Block = s.logical + b - s.start
			}
			return o
		}
	}
	return Owner{}
}

// InodesIn gives the inodes in use that a block of an inode table holds.
func (fs *FS) InodesIn(at, n uint64) []*Inode {
	var out []*Inode
	per := fs.BlockSize / fs.inodeSize
	for b := at / fs.BlockSize; b*fs.BlockSize < at+n; b++ {
		for g, x := range fs.groups {
			if b < x.inodeTable || b >= x.inodeTable+(fs.inodesPerGroup+per-1)/per {
				continue
			}
			first := uint64(g)*fs.inodesPerGroup + (b-x.inodeTable)*per + 1
			for i := range per {
				if node := fs.inodes[uint32(first+i)]; node != nil {
					out = append(out, node)
				}
			}
		}
	}
	return out
}

// Files gives every inode in use.
func (fs *FS) Files() map[uint32]*Inode { return fs.inodes }

// Allocated gives how many bytes of the disk a file has.
func (fs *FS) Allocated() map[uint32]uint64 {
	out := map[uint32]uint64{}
	for _, s := range fs.owned {
		if s.kind == KindData && !s.unwritten {
			out[s.inode.Number] += s.count * fs.BlockSize
		}
	}
	return out
}
