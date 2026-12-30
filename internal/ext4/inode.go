package ext4

import (
	"sort"
	"time"
)

const (
	flagExtents = 0x80000
	flagInline  = 0x10000000

	typeMask    = 0xF000
	typeDir     = 0x4000
	typeRegular = 0x8000
	typeSymlink = 0xA000
)

// Inode is a file, a directory, or anything else with a name, or a file with no name left that a program still holds.
type Inode struct {
	Number         uint32
	Mode           uint16
	UID, GID       uint32
	Links          uint16
	Size           uint64
	Modified, Born time.Time
	Changed        time.Time
	Generation     uint32
	Paths          []string // every name it has, from the root of the filesystem
	flags          uint32
	attributes     uint64
	body           [60]byte
}

// Regular reports whether it is a plain file.
func (n *Inode) Regular() bool { return n.Mode&typeMask == typeRegular }

// Directory reports whether it is a directory.
func (n *Inode) Directory() bool { return n.Mode&typeMask == typeDir }

// Kind says what a block of the disk is.
type Kind uint8

// The kinds of block.
const (
	KindFree        Kind = iota // in no file and no part of the bookkeeping
	KindData                    // contents of a file
	KindDirectory               // names in a directory
	KindTree                    // where the rest of a file's blocks are
	KindAttributes              // extended attributes
	KindJournal                 // the filesystem's journal
	KindSuper                   // a superblock or group descriptors
	KindBlockBitmap             // which blocks are in use
	KindInodeBitmap             // which inodes are in use
	KindInodeTable              // inodes: sizes, times, owners, modes
	KindReserved                // kept for the filesystem itself
)

var kindNames = [...]string{"free", "data", "directory", "extent tree", "attributes", "journal", "superblock", "block bitmap", "inode bitmap", "inode table", "reserved"}

func (k Kind) String() string { return kindNames[k] }

// span is a run of blocks with one owner.
type span struct {
	start, count uint64
	logical      uint64 // the run's first block, counted from the start of the file
	kind         Kind
	inode        *Inode
	unwritten    bool
}

// inode reads one inode, whether or not it is in use.
func (fs *FS) inode(number uint32) (*Inode, error) {
	g, i := uint64(number-1)/fs.inodesPerGroup, uint64(number-1)%fs.inodesPerGroup
	if number == 0 || g >= uint64(len(fs.groups)) {
		return nil, unsupported("an inode number past the last")
	}
	b, err := fs.block(fs.groups[g].inodeTable + i*fs.inodeSize/fs.BlockSize)
	if err != nil {
		return nil, err
	}
	return fs.parse(number, b[i*fs.inodeSize%fs.BlockSize:][:fs.inodeSize]), nil
}

func (fs *FS) parse(number uint32, b []byte) *Inode {
	n := &Inode{
		Number:     number,
		Mode:       le.Uint16(b),
		UID:        uint32(le.Uint16(b[2:])) | uint32(le.Uint16(b[0x78:]))<<16,
		GID:        uint32(le.Uint16(b[0x18:])) | uint32(le.Uint16(b[0x7A:]))<<16,
		Links:      le.Uint16(b[0x1A:]),
		Size:       uint64(le.Uint32(b[4:])) | uint64(le.Uint32(b[0x6C:]))<<32,
		Generation: le.Uint32(b[0x64:]),
		flags:      le.Uint32(b[0x20:]),
		attributes: uint64(le.Uint32(b[0x68:])) | uint64(le.Uint16(b[0x76:]))<<32,
	}
	copy(n.body[:], b[0x28:])
	extra := uint64(0)
	if fs.inodeSize > 128 {
		extra = uint64(le.Uint16(b[0x80:]))
	}
	stamp := func(seconds, more uint64) time.Time {
		s, ns := int64(int32(le.Uint32(b[seconds:]))), int64(0)
		if more+4 <= 128+extra {
			x := le.Uint32(b[more:])
			s, ns = s+int64(x&3)<<32, int64(x>>2)
		}
		return time.Unix(s, ns).UTC()
	}
	n.Changed, n.Modified = stamp(0xC, 0x84), stamp(0x10, 0x88)
	if 0x94 <= 128+extra {
		n.Born = stamp(0x90, 0x94)
	}
	return n
}

// readInodes finds every inode in use and the blocks each one has.
func (fs *FS) readInodes() error {
	fs.inodes, fs.owned, fs.shared, fs.trees = map[uint32]*Inode{}, nil, map[uint64][]*Inode{}, nil
	unusedKnown := fs.ro&(roGdtCsum|roMetadataCsum) != 0
	perBlock := fs.BlockSize / fs.inodeSize
	for g, x := range fs.groups {
		count := fs.inodesPerGroup
		if unusedKnown {
			if x.flags&1 != 0 { // no inode of this group was ever used
				continue
			}
			count -= min(count, uint64(x.itableUnused))
		}
		for i := uint64(0); i < count; i += perBlock {
			b, err := fs.block(x.inodeTable + i/perBlock)
			if err != nil {
				return err
			}
			for j := uint64(0); j < perBlock && i+j < count; j++ {
				raw := b[j*fs.inodeSize:][:fs.inodeSize]
				number := uint32(uint64(g)*fs.inodesPerGroup + i + j + 1)
				inUse := le.Uint16(raw[0x1A:]) != 0 || (le.Uint16(raw) != 0 && fs.orphan(raw))
				if !inUse && number != journalInode && number != resizeInode {
					continue
				}
				if err := fs.add(fs.parse(number, raw)); err != nil {
					return err
				}
			}
		}
	}
	fs.bookkeeping()
	sort.Slice(fs.owned, func(i, j int) bool { return fs.owned[i].start < fs.owned[j].start })
	return nil
}

// orphan tells a file that lost its last name but is still open from one that is gone: a file that is gone has the
// time of its deletion where the other has the next orphan's number, or nothing.
func (fs *FS) orphan(raw []byte) bool {
	deleted := le.Uint32(raw[0x14:])
	return deleted == 0 || uint64(deleted) <= fs.inodesPerGroup*uint64(len(fs.groups))
}

func (fs *FS) add(n *Inode) error {
	fs.inodes[n.Number] = n
	if n.attributes != 0 {
		fs.shared[n.attributes] = append(fs.shared[n.attributes], n)
	}
	return fs.mapInode(n, func(s span) { fs.owned = append(fs.owned, s) })
}

// mapInode gives every run of blocks an inode has.
func (fs *FS) mapInode(n *Inode, give func(span)) error {
	kind := KindData
	switch {
	case n.Number == journalInode:
		kind = KindJournal
	case n.Number == resizeInode:
		kind = KindReserved
	case n.Directory():
		kind = KindDirectory
	case n.Mode&typeMask == typeSymlink && n.flags&flagExtents == 0 && n.Size < 60:
		return nil // the target is in the inode itself
	case !n.Regular() && n.Mode&typeMask != typeSymlink && n.Mode != 0:
		return nil // a device, a pipe or a socket
	}
	if n.flags&flagInline != 0 {
		return unsupported("contents inside inode %d", n.Number)
	}
	if n.flags&flagExtents != 0 {
		return fs.extentTree(n, n.body[:], kind, give, 0)
	}
	for i := uint64(0); i < 12; i++ {
		if b := uint64(le.Uint32(n.body[i*4:])); b != 0 {
			if b >= fs.Blocks {
				return unsupported("inode %d points past the end of the disk", n.Number)
			}
			give(span{b, 1, i, kind, n, false})
		}
	}
	per, logical := fs.BlockSize/4, uint64(12)
	for depth, slot := 1, 12; slot < 15; depth, slot = depth+1, slot+1 {
		if b := uint64(le.Uint32(n.body[slot*4:])); b != 0 {
			if err := fs.pointers(n, b, depth, logical, kind, give); err != nil {
				return err
			}
		}
		covers := uint64(1)
		for range depth {
			covers *= per
		}
		logical += covers
	}
	return nil
}

// tree reads a block that says where other blocks of a file are. It belongs to one file and has one place in it: a block
// that comes up twice would have the walk go round and round.
func (fs *FS) tree(n *Inode, at uint64) ([]byte, error) {
	if at >= fs.Blocks {
		return nil, unsupported("inode %d points past the end of the disk", n.Number)
	}
	if fs.trees[at] {
		return nil, unsupported("inode %d has a block that was another's already", n.Number)
	}
	if fs.trees == nil {
		fs.trees = map[uint64]bool{}
	}
	fs.trees[at] = true
	return fs.block(at)
}

func (fs *FS) pointers(n *Inode, at uint64, depth int, logical uint64, kind Kind, give func(span)) error {
	b, err := fs.tree(n, at)
	if err != nil {
		return err
	}
	give(span{at, 1, logical, KindTree, n, false})
	covers := uint64(1)
	for range depth - 1 {
		covers *= fs.BlockSize / 4
	}
	for i := uint64(0); i < fs.BlockSize/4; i++ {
		x := uint64(le.Uint32(b[i*4:]))
		if x == 0 {
			continue
		}
		if depth == 1 {
			if x >= fs.Blocks {
				return unsupported("inode %d points past the end of the disk", n.Number)
			}
			give(span{x, 1, logical + i, kind, n, false})
		} else if err := fs.pointers(n, x, depth-1, logical+i*covers, kind, give); err != nil {
			return err
		}
	}
	return nil
}

func (fs *FS) extentTree(n *Inode, b []byte, kind Kind, give func(span), level int) error {
	entries, depth := int(le.Uint16(b[2:])), le.Uint16(b[6:])
	if le.Uint16(b) != 0xF30A || 12+entries*12 > len(b) || level > 6 {
		return unsupported("inode %d has a broken extent tree", n.Number)
	}
	for i := range entries {
		e := b[12+i*12:]
		if depth == 0 {
			count, unwritten := uint64(le.Uint16(e[4:])), false
			if count > 32768 {
				count, unwritten = count-32768, true
			}
			start := uint64(le.Uint32(e[8:])) | uint64(le.Uint16(e[6:]))<<32
			if start+count > fs.Blocks {
				return unsupported("inode %d points past the end of the disk", n.Number)
			}
			give(span{start, count, uint64(le.Uint32(e)), kind, n, unwritten})
			continue
		}
		leaf := uint64(le.Uint32(e[4:])) | uint64(le.Uint16(e[8:]))<<32
		next, err := fs.tree(n, leaf)
		if err != nil {
			return err
		}
		give(span{leaf, 1, uint64(le.Uint32(e)), KindTree, n, false})
		if err := fs.extentTree(n, next, kind, give, level+1); err != nil {
			return err
		}
	}
	return nil
}

// bookkeeping gives the blocks that belong to no inode their kind.
func (fs *FS) bookkeeping() {
	give := func(start, count uint64, kind Kind) {
		fs.owned = append(fs.owned, span{start: start, count: count, kind: kind})
	}
	if fs.first > 0 {
		give(0, fs.first, KindReserved)
	}
	perBlock, table := fs.BlockSize/fs.descSize, fs.inodeTableBlocks()
	descriptors := (uint64(len(fs.groups)) + perBlock - 1) / perBlock
	for g, x := range fs.groups {
		at := fs.first + uint64(g)*fs.perGroup
		if fs.hasSuper(uint64(g)) {
			give(at, 1, KindSuper)
			if n := min(descriptors, fs.metaStart(descriptors)); n > 0 {
				give(at+1, n, KindSuper)
			}
		}
		if fs.incompat&incompatMetaBG != 0 && uint64(g)/perBlock >= fs.firstMetaBG {
			if in := uint64(g) % perBlock; in == 0 || in == 1 || in == perBlock-1 {
				if fs.hasSuper(uint64(g)) {
					at++
				}
				give(at, 1, KindSuper)
			}
		}
		give(x.blockBitmap, 1, KindBlockBitmap)
		give(x.inodeBitmap, 1, KindInodeBitmap)
		give(x.inodeTable, table, KindInodeTable)
	}
}

func (fs *FS) metaStart(descriptors uint64) uint64 {
	if fs.incompat&incompatMetaBG != 0 {
		return fs.firstMetaBG
	}
	return descriptors
}
