// Package ext4 reads an ext4 filesystem out of a disk of a point, without mounting it, and says what every block of
// the disk is: which file it belongs to and where in that file, or which part of the filesystem's own bookkeeping.
//
// It reads the filesystem as a mount would find it. A file made in the last seconds before a capture is often only in
// the journal, so the journal is replayed first, in memory.
package ext4

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

var le = binary.LittleEndian

// ErrUnsupported means the disk holds something this package would have to guess at. It never guesses.
var ErrUnsupported = errors.New("not an ext4 filesystem this program can read")

func unsupported(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrUnsupported}, a...)...)
}

const (
	compatFastCommit   = 0x400
	compatSparseSuper2 = 0x200
	compatOrphanFile   = 0x1000

	incompatRecover    = 0x4
	incompatJournalDev = 0x8
	incompatMetaBG     = 0x10
	incompatExtents    = 0x40
	incompat64bit      = 0x80
	incompatMMP        = 0x100
	incompatFlexBG     = 0x200
	incompatFiletype   = 0x2
	incompatCsumSeed   = 0x2000
	incompatLargeDir   = 0x4000

	roSparseSuper  = 0x1
	roGdtCsum      = 0x10
	roBigalloc     = 0x200
	roMetadataCsum = 0x400

	knownIncompat = incompatFiletype | incompatRecover | incompatMetaBG | incompatExtents | incompat64bit |
		incompatMMP | incompatFlexBG | incompatCsumSeed | incompatLargeDir

	journalInode = 8
	resizeInode  = 7
	rootInode    = 2
)

type group struct {
	blockBitmap, inodeBitmap, inodeTable uint64
	itableUnused                         uint32
	flags                                uint16
}

// FS is an open filesystem.
type FS struct {
	dev     io.ReaderAt
	overlay map[uint64][]byte // blocks the journal holds a newer version of

	BlockSize   uint64
	Blocks      uint64
	LastMounted string // the directory it was last mounted on, as the filesystem noted it
	Replayed    int    // blocks taken from the journal

	first, perGroup, inodesPerGroup uint64
	inodeSize, descSize             uint64
	compat, incompat, ro            uint32
	reservedGDT, firstMetaBG        uint64
	backups                         [2]uint32
	orphanFile                      uint32
	groups                          []group

	inodes map[uint32]*Inode
	owned  []span
	trees  map[uint64]bool     // blocks that say where a file's other blocks are, and were read
	shared map[uint64][]*Inode // blocks of extended attributes, which files can share
}

// Open reads the filesystem's shape, its journal, all its inodes and all its directories.
func Open(dev io.ReaderAt, size uint64) (*FS, error) {
	fs := &FS{dev: dev, overlay: map[uint64][]byte{}}
	if err := fs.super(size); err != nil {
		return nil, err
	}
	if fs.incompat&incompatRecover != 0 {
		if err := fs.replay(); err != nil {
			return nil, err
		}
		if err := fs.super(size); err != nil { // the journal may hold a newer superblock and descriptors
			return nil, err
		}
	}
	if err := fs.readInodes(); err != nil {
		return nil, err
	}
	return fs, fs.names()
}

func (fs *FS) super(size uint64) error {
	sb := make([]byte, 1024)
	if fs.BlockSize == 0 {
		if size < 2048 {
			return unsupported("the disk has no room for one")
		}
		if _, err := fs.dev.ReadAt(sb, 1024); err != nil {
			return fmt.Errorf("the superblock: %w", err)
		}
	} else {
		// After the replay, read it through the overlay.
		b, err := fs.block(1024 / fs.BlockSize)
		if err != nil {
			return err
		}
		copy(sb, b[1024%fs.BlockSize:])
	}
	if le.Uint16(sb[0x38:]) != 0xEF53 {
		return unsupported("no ext4 superblock")
	}
	shift := le.Uint32(sb[0x18:])
	if shift > 2 {
		return unsupported("blocks larger than 4 KiB")
	}
	blockSize := uint64(1024) << shift
	if fs.BlockSize != 0 && fs.BlockSize != blockSize {
		return unsupported("a journal of a filesystem with other blocks")
	}
	fs.BlockSize = blockSize
	fs.compat, fs.incompat, fs.ro = le.Uint32(sb[0x5C:]), le.Uint32(sb[0x60:]), le.Uint32(sb[0x64:])
	if odd := fs.incompat &^ knownIncompat; odd != 0 {
		return unsupported("feature bits %#x", odd)
	}
	if fs.ro&roBigalloc != 0 {
		return unsupported("clusters of blocks")
	}
	fs.Blocks = uint64(le.Uint32(sb[0x4:]))
	fs.first = uint64(le.Uint32(sb[0x14:]))
	fs.perGroup, fs.inodesPerGroup = uint64(le.Uint32(sb[0x20:])), uint64(le.Uint32(sb[0x28:]))
	fs.inodeSize, fs.descSize = uint64(le.Uint16(sb[0x58:])), 32
	fs.reservedGDT = uint64(le.Uint16(sb[0xCE:]))
	fs.firstMetaBG = uint64(le.Uint32(sb[0x104:]))
	fs.backups = [2]uint32{le.Uint32(sb[0x24C:]), le.Uint32(sb[0x250:])}
	if fs.compat&compatOrphanFile != 0 {
		fs.orphanFile = le.Uint32(sb[0x280:])
	}
	if fs.incompat&incompat64bit != 0 {
		fs.Blocks |= uint64(le.Uint32(sb[0x150:])) << 32
		fs.descSize = uint64(le.Uint16(sb[0xFE:]))
	}
	fs.LastMounted = text(sb[0x88 : 0x88+64])
	// The kernel mounts nothing else either. Everything below relies on it: that inodes and descriptors fill a block
	// without a rest, that one block has a bit for each block and each inode of a group, and that no sum of these
	// numbers is too large.
	if !fits(fs.inodeSize, 128, fs.BlockSize) || !fits(fs.descSize, 32, 1024) || fs.Blocks > size/fs.BlockSize || fs.Blocks <= fs.first ||
		fs.perGroup == 0 || fs.perGroup > fs.BlockSize*8 || fs.inodesPerGroup < fs.BlockSize/fs.inodeSize || fs.inodesPerGroup > fs.BlockSize*8 {
		return unsupported("a superblock that does not fit the disk")
	}
	count := (fs.Blocks - fs.first + fs.perGroup - 1) / fs.perGroup
	if count > math.MaxUint32/fs.inodesPerGroup {
		return unsupported("more inodes than there are numbers for")
	}
	fs.groups = nil // it grows with what is read, and not with what the superblock says
	perBlock, table := fs.BlockSize/fs.descSize, fs.inodeTableBlocks()
	for g := uint64(0); g < count; g += perBlock {
		b, err := fs.block(fs.descriptorBlock(g / perBlock))
		if err != nil {
			return err
		}
		for i := uint64(0); i < perBlock && g+i < count; i++ {
			d := b[i*fs.descSize:]
			x := group{uint64(le.Uint32(d)), uint64(le.Uint32(d[4:])), uint64(le.Uint32(d[8:])), uint32(le.Uint16(d[0x1C:])), le.Uint16(d[0x12:])}
			if fs.descSize >= 64 {
				x.blockBitmap |= uint64(le.Uint32(d[0x20:])) << 32
				x.inodeBitmap |= uint64(le.Uint32(d[0x24:])) << 32
				x.inodeTable |= uint64(le.Uint32(d[0x28:])) << 32
				x.itableUnused |= uint32(le.Uint16(d[0x32:])) << 16
			}
			if x.blockBitmap >= fs.Blocks || x.inodeBitmap >= fs.Blocks || x.inodeTable <= fs.first || x.inodeTable > fs.Blocks || table > fs.Blocks-x.inodeTable {
				return unsupported("group %d has its inodes outside the disk", g+i)
			}
			fs.groups = append(fs.groups, x)
		}
	}
	return nil
}

// fits reports whether a size is a power of two between two others.
func fits(n, least, most uint64) bool { return n >= least && n <= most && n&(n-1) == 0 }

func (fs *FS) inodeTableBlocks() uint64 {
	return (fs.inodesPerGroup*fs.inodeSize + fs.BlockSize - 1) / fs.BlockSize
}

// descriptorBlock gives where the nth block of group descriptors is.
func (fs *FS) descriptorBlock(n uint64) uint64 {
	if fs.incompat&incompatMetaBG == 0 || n < fs.firstMetaBG {
		return fs.first + 1 + n
	}
	g := n * (fs.BlockSize / fs.descSize)
	at := fs.first + g*fs.perGroup
	if fs.hasSuper(g) {
		at++
	}
	return at
}

func (fs *FS) hasSuper(g uint64) bool {
	if g == 0 {
		return true
	}
	if fs.compat&compatSparseSuper2 != 0 {
		return g == uint64(fs.backups[0]) || g == uint64(fs.backups[1])
	}
	if g == 1 || fs.ro&roSparseSuper == 0 {
		return true
	}
	for _, base := range []uint64{3, 5, 7} {
		for p := base; p <= g; p *= base {
			if p == g {
				return true
			}
		}
	}
	return false
}

// block reads one block, or the journal's newer version of it.
func (fs *FS) block(n uint64) ([]byte, error) {
	if b := fs.overlay[n]; b != nil {
		return b, nil
	}
	return fs.raw(n)
}

func (fs *FS) raw(n uint64) ([]byte, error) {
	if n >= fs.Blocks {
		return nil, unsupported("block %d is past the end of the disk", n)
	}
	b := make([]byte, fs.BlockSize)
	if _, err := fs.dev.ReadAt(b, int64(n*fs.BlockSize)); err != nil {
		return nil, fmt.Errorf("block %d: %w", n, err)
	}
	return b, nil
}

func text(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}
