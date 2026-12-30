package ext4

import (
	"bytes"
	"errors"
	"testing"

	"github.com/aoyamari/warmscene/internal/ext4test"
)

const small = ext4test.BlockSize

func TestTiny(t *testing.T) {
	b := ext4test.Tiny()
	fs, err := Open(bytes.NewReader(b), uint64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	for block, want := range map[uint64]string{8: "/old", 10: "/old", 12: "/new", 13: "/new"} {
		if o := fs.owner(block); o.Kind != KindData || len(o.Inode.Paths) != 1 || o.Inode.Paths[0] != want {
			t.Errorf("block %d: %+v", block, o)
		}
	}
	if fs.owner(9).Kind != KindTree || fs.owner(11).Kind != KindTree || fs.owner(20).Kind != KindFree {
		t.Error("the blocks that hold no contents are taken for something else")
	}
}

// TestDamaged is of filesystems that say what cannot be. Each is refused, and none makes the program stop, go on for
// ever, or ask for more memory than there is.
func TestDamaged(t *testing.T) {
	const super, inodes = 1024, 5 * small
	set16 := func(at int, x uint16) func([]byte) { return func(b []byte) { le.PutUint16(b[at:], x) } }
	set32 := func(at int, x uint32) func([]byte) { return func(b []byte) { le.PutUint32(b[at:], x) } }
	all := func(do ...func([]byte)) func([]byte) {
		return func(b []byte) {
			for _, f := range do {
				f(b)
			}
		}
	}
	wide := all(set32(super+0x60, incompatFiletype|incompatExtents|incompat64bit), set16(super+0xFE, 64))
	body := func(number int) int { return inodes + (number-1)*128 + 0x28 }
	for name, harm := range map[string]func([]byte){
		"so many blocks that their size is 0":     all(wide, set32(super+0x4, 0), set32(super+0x150, 1<<22)),
		"so many blocks that their size is small": all(wide, set32(super+0x150, 1<<22)),
		"more blocks than the disk has":           set32(super+0x4, 33),
		"inodes that do not fill a block":         all(set16(super+0x58, 144), set32(super+0x60, incompatFiletype|incompatExtents|incompatRecover)),
		"inodes larger than a block":              set16(super+0x58, 2048),
		"descriptors larger than a block":         all(wide, set16(super+0xFE, 4096)),
		"descriptors that do not fill a block":    all(wide, set16(super+0xFE, 96)),
		"groups of no blocks":                     set32(super+0x20, 0),
		"groups larger than their bitmap":         set32(super+0x20, 1<<31),
		"groups of no inodes":                     set32(super+0x28, 0),
		"more inodes than a bitmap has bits":      set32(super+0x28, 1<<31),
		"inodes outside the disk":                 set32(2*small+8, 31),
		"inodes in the superblock":                set32(2*small+8, 1),
		"a directory past the end":                set32(body(rootInode), 1<<30),
		"a file past the end":                     set32(body(11), 32),
		"a file that goes on past the end":        set32(9*small, 32),
		"a file whose pointers are its pointers": all(set32(body(11)+14*4, 9), func(b []byte) {
			for i := 0; i < small; i += 4 {
				le.PutUint32(b[9*small+i:], 9)
			}
		}),
		"a tree that is its own branch": func(b []byte) {
			x := b[11*small:]
			le.PutUint16(x[2:], 84)
			le.PutUint16(x[6:], 1)
			for i := range 84 {
				clear(x[12+i*12:][:12])
				le.PutUint32(x[12+i*12+4:], 11)
			}
		},
		"extents with more entries than room": set16(11*small+2, 200),
	} {
		t.Run(name, func(t *testing.T) {
			b := ext4test.Tiny()
			harm(b)
			if _, err := Open(bytes.NewReader(b), uint64(len(b))); !errors.Is(err, ErrUnsupported) {
				t.Errorf("got %v", err)
			}
		})
	}
}

// FuzzOpen reads disks that hold anything at all, and asks of every block what it is.
func FuzzOpen(f *testing.F) {
	f.Add(ext4test.Tiny())
	recover := ext4test.Tiny()
	le.PutUint32(recover[1024+0x60:], incompatFiletype|incompatExtents|incompatRecover)
	journal := recover[5*small+(journalInode-1)*128:]
	le.PutUint16(journal, typeRegular)
	for i := range uint32(6) {
		le.PutUint32(journal[0x28+i*4:], 20+i)
	}
	for i, x := range []uint32{jbdMagic, 4, 0, small, 6, 1, 1, 1} {
		be.PutUint32(recover[20*small+i*4:], x)
	}
	for i, x := range []uint32{jbdMagic, jbdDescriptor, 1, 7, tagSame | tagLast} {
		be.PutUint32(recover[21*small+i*4:], x)
	}
	copy(recover[22*small:], recover[7*small:8*small])
	for i, x := range []uint32{jbdMagic, jbdCommit, 1} {
		be.PutUint32(recover[23*small+i*4:], x)
	}
	if fs, err := Open(bytes.NewReader(recover), uint64(len(recover))); err != nil || fs.Replayed != 1 {
		f.Fatal("the one with a journal is not whole: ", err)
	}
	f.Add(recover)
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 1<<18 {
			return
		}
		fs, err := Open(bytes.NewReader(b), uint64(len(b)))
		if err != nil {
			return
		}
		fs.Allocated()
		for at := uint64(0); at < uint64(len(b)); at += 4096 {
			fs.Owners(at, 4096)
			fs.InodesIn(at, 4096)
		}
	})
}
