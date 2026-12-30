// Package ext4test makes a small ext4 filesystem for tests. It shares nothing with the package that reads them.
package ext4test

import "encoding/binary"

// BlockSize is the size of a block of the filesystem Tiny makes.
const BlockSize = 1024

// Tiny is a whole filesystem of 32 blocks, written out by hand. Its root directory has two files: /old, whose blocks 8
// and 10 are found the old way, the second through a block of pointers, 9; and /new, whose blocks 12 and 13 are found
// through a tree of extents, 11.
func Tiny() []byte {
	le := binary.LittleEndian
	b := make([]byte, 32*BlockSize)
	super := b[1024:]
	for at, x := range map[int]uint32{
		0x0:  16,         // inodes
		0x4:  32,         // blocks
		0x14: 1,          // the first of them
		0x20: 8192,       // blocks in a group
		0x28: 16,         // inodes in a group
		0x60: 0x2 | 0x40, // names have a kind, and there are extents
	} {
		le.PutUint32(super[at:], x)
	}
	le.PutUint16(super[0x38:], 0xEF53)
	le.PutUint16(super[0x58:], 128)       // bytes of an inode
	for i, x := range []uint32{3, 4, 5} { // the two bitmaps, and the inodes in 5 and 6
		le.PutUint32(b[2*BlockSize+i*4:], x)
	}

	const directory, file, byExtents = 0x4000 | 0o755, 0x8000 | 0o644, 0x80000
	inode := func(number int, mode uint16, blocks, flags uint32) []byte {
		x := b[5*BlockSize+(number-1)*128:]
		le.PutUint16(x, mode)
		le.PutUint32(x[4:], blocks*BlockSize)
		le.PutUint16(x[0x1A:], 1)
		le.PutUint32(x[0x20:], flags)
		return x[0x28:]
	}
	le.PutUint32(inode(2, directory, 1, 0), 7)
	old := inode(11, file, 13, 0)
	le.PutUint32(old, 8)
	le.PutUint32(old[12*4:], 9)
	le.PutUint32(b[9*BlockSize:], 10)

	tree := inode(12, file, 2, byExtents)
	for i, x := range []uint16{0xF30A, 1, 4, 1} { // one entry, and there is a level below
		le.PutUint16(tree[i*2:], x)
	}
	le.PutUint32(tree[16:], 11)
	leaf := b[11*BlockSize:]
	for i, x := range []uint16{0xF30A, 1, 84, 0} {
		le.PutUint16(leaf[i*2:], x)
	}
	le.PutUint16(leaf[16:], 2)
	le.PutUint32(leaf[20:], 12)

	at := 7 * BlockSize
	for _, x := range []struct {
		inode uint32
		size  int
		name  string
	}{{2, 12, "."}, {2, 12, ".."}, {11, 12, "old"}, {12, BlockSize - 36, "new"}} {
		le.PutUint32(b[at:], x.inode)
		le.PutUint16(b[at+4:], uint16(x.size))
		b[at+6] = byte(len(x.name))
		copy(b[at+8:], x.name)
		at += x.size
	}
	return b
}
