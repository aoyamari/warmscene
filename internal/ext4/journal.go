package ext4

import (
	"encoding/binary"
	"hash/crc32"
)

var (
	be         = binary.BigEndian
	castagnoli = crc32.MakeTable(crc32.Castagnoli)
)

// chksum is the kernel's crc32c: no inversion at either end.
func chksum(seed uint32, b []byte) uint32 { return ^crc32.Update(^seed, castagnoli, b) }

const (
	jbdMagic      = 0xC03B3998
	jbdDescriptor = 1
	jbdCommit     = 2
	jbdRevoke     = 5

	jbd64bit      = 0x2
	jbdAsync      = 0x4
	jbdCsum2      = 0x8
	jbdCsum3      = 0x10
	jbdFastCommit = 0x20

	tagEscape = 1
	tagSame   = 2
	tagLast   = 8
)

type tagged struct {
	to, from uint64 // the block's home, and where in the journal its copy is
	escaped  bool
	sum      uint32
}

type transaction struct {
	sequence uint32
	blocks   []tagged
	revoked  []uint64
}

// replay does in memory what a mount does with a journal that was not emptied: every block of every transaction that
// was committed takes the place of the block on the disk, unless a later transaction revoked it.
func (fs *FS) replay() error {
	node, err := fs.inode(journalInode)
	if err != nil {
		return err
	}
	var spans []span
	if err := fs.mapInode(node, func(s span) { spans = append(spans, s) }); err != nil {
		return err
	}
	at := func(n uint64) (uint64, bool) {
		for _, s := range spans {
			if s.kind == KindJournal && n >= s.logical && n < s.logical+s.count {
				return s.start + n - s.logical, true
			}
		}
		return 0, false
	}
	read := func(n uint64) ([]byte, error) {
		home, ok := at(n)
		if !ok {
			return nil, unsupported("a journal with a hole in it")
		}
		return fs.raw(home)
	}

	sb, err := read(0)
	if err != nil {
		return err
	}
	kind := be.Uint32(sb[4:])
	if be.Uint32(sb) != jbdMagic || (kind != 3 && kind != 4) || uint64(be.Uint32(sb[0xC:])) != fs.BlockSize {
		return unsupported("a journal of another kind")
	}
	length, first := uint64(be.Uint32(sb[0x10:])), uint64(be.Uint32(sb[0x14:]))
	sequence, next := be.Uint32(sb[0x18:]), uint64(be.Uint32(sb[0x1C:]))
	var features uint32
	if kind == 4 {
		features = be.Uint32(sb[0x28:])
	}
	if features&jbdFastCommit != 0 || fs.compat&compatFastCommit != 0 {
		return unsupported("a journal with fast commits")
	}
	if next == 0 {
		return nil // emptied
	}
	if length > fs.Blocks {
		return unsupported("a journal longer than the disk")
	}
	seed := chksum(^uint32(0), sb[0x30:0x40])
	checked := features&(jbdCsum2|jbdCsum3) != 0
	step := func() {
		if next++; next >= length {
			next = first
		}
	}

	var done []transaction
	now := transaction{sequence: sequence}
	for seen := uint64(0); seen < length; seen++ {
		b, err := read(next)
		if err != nil {
			return err
		}
		if be.Uint32(b) != jbdMagic || be.Uint32(b[8:]) != now.sequence {
			break // the end of what was written
		}
		switch be.Uint32(b[4:]) {
		case jbdDescriptor:
			if checked && !tailMatches(b, seed) {
				goto finished
			}
			list, err := tags(b, features)
			if err != nil {
				return err
			}
			for _, t := range list {
				step()
				seen++
				t.from = next
				now.blocks = append(now.blocks, t)
			}
		case jbdRevoke:
			if checked && !tailMatches(b, seed) {
				goto finished
			}
			size := 4
			if features&jbd64bit != 0 {
				size = 8
			}
			for i := 16; i+size <= min(int(be.Uint32(b[12:])), len(b)); i += size {
				if size == 8 {
					now.revoked = append(now.revoked, be.Uint64(b[i:]))
				} else {
					now.revoked = append(now.revoked, uint64(be.Uint32(b[i:])))
				}
			}
		case jbdCommit:
			done = append(done, now)
			now = transaction{sequence: now.sequence + 1}
		default:
			goto finished
		}
		step()
	}
finished:
	revoked := map[uint64]uint32{}
	for _, t := range done {
		for _, n := range t.revoked {
			revoked[n] = t.sequence
		}
	}
	for _, t := range done {
		for _, x := range t.blocks {
			if last, ok := revoked[x.to]; ok && last >= t.sequence {
				continue
			}
			b, err := read(x.from)
			if err != nil {
				return err
			}
			if checked {
				var number [4]byte
				be.PutUint32(number[:], t.sequence)
				sum := chksum(chksum(seed, number[:]), b)
				if features&jbdCsum3 == 0 {
					sum &= 0xFFFF
				}
				if sum != x.sum {
					return unsupported("a block in the journal fails its checksum")
				}
			}
			if x.escaped {
				be.PutUint32(b, jbdMagic)
			}
			fs.overlay[x.to] = b
		}
	}
	fs.Replayed = len(fs.overlay)
	return nil
}

func tailMatches(b []byte, seed uint32) bool {
	c := append([]byte(nil), b...)
	clear(c[len(c)-4:])
	return chksum(seed, c) == be.Uint32(b[len(b)-4:])
}

// tags reads a descriptor block: the homes of the blocks that follow it in the journal.
func tags(b []byte, features uint32) ([]tagged, error) {
	size, end := 8, len(b)
	switch {
	case features&jbdCsum3 != 0:
		size = 16
	case features&jbd64bit != 0:
		size = 12
	}
	if features&(jbdCsum2|jbdCsum3) != 0 {
		end -= 4
	}
	if features&jbdCsum2 != 0 && features&jbdCsum3 == 0 {
		return nil, unsupported("a journal with checksums of version 2")
	}
	var out []tagged
	for i := 12; i+size <= end; {
		t, flags := tagged{to: uint64(be.Uint32(b[i:]))}, uint32(0)
		if size == 16 {
			flags = be.Uint32(b[i+4:])
			t.to |= uint64(be.Uint32(b[i+8:])) << 32
			t.sum = be.Uint32(b[i+12:])
		} else {
			flags = uint32(be.Uint16(b[i+6:]))
			if size == 12 {
				t.to |= uint64(be.Uint32(b[i+8:])) << 32
			}
		}
		t.escaped = flags&tagEscape != 0
		out = append(out, t)
		i += size
		if flags&tagSame == 0 {
			i += 16
		}
		if flags&tagLast != 0 {
			return out, nil
		}
	}
	return out, nil
}
