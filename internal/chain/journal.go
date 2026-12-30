package chain

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// The rows of the record are in a store of the fjall library (3.1). Every change of a row is first written to the end
// of the store's journal, as a batch:
//
//	start  1, the number of items (4 bytes), a sequence number (8)
//	item   2, kind (1), compression (1), keyspace (8), lengths of the key (2), the value (4) and the value as written
//	       (4), the key, the value
//	clear  4, keyspace (8), in the place of an item: every row of a kind is gone
//	end    3, a checksum (8), "FJL" and 3
//
// All numbers are little-endian. Keys are never compressed. A new journal file is 64 MiB of zeros from its first moment
// on, so its size says nothing about how far it is written.
type journal struct {
	Number uint64 `json:"number"`
	Inode  uint64 `json:"inode"`
	path   string
}

// journals lists the journal files of a store, oldest first.
func journals(store string) ([]journal, error) {
	entries, err := os.ReadDir(store)
	if err != nil {
		return nil, err
	}
	var out []journal
	for _, e := range entries {
		name, is := strings.CutSuffix(e.Name(), ".jnl")
		number, err := strconv.ParseUint(name, 10, 64)
		if !is || err != nil {
			continue
		}
		at, err := inode(filepath.Join(store, e.Name()))
		if err != nil {
			return nil, err
		}
		out = append(out, journal{number, at, filepath.Join(store, e.Name())})
	}
	slices.SortFunc(out, func(a, b journal) int {
		if a.Number < b.Number {
			return -1
		}
		return 1
	})
	return out, nil
}

func inode(path string) (uint64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fs.ErrInvalid
	}
	return s.Ino, nil
}

// errCleared is for a journal that says all rows of a kind are gone.
var errCleared = errors.New("the journal clears a whole kind of rows")

// follow reads batches up to the end of what is written, and calls key for the key of every change in a whole batch. It
// gives how many bytes the whole batches have. An error means that something after them is not a whole batch.
func follow(from io.Reader, key func([]byte)) (int64, error) {
	var (
		r     = bufio.NewReaderSize(from, 1<<20)
		whole int64
		head  [24]byte
		keys  bytes.Buffer
		sizes []int
	)
	for {
		tag, err := r.ReadByte()
		if err == io.EOF || (err == nil && tag == 0) {
			return whole, nil
		}
		if err != nil {
			return whole, err
		}
		if tag != 1 {
			return whole, fmt.Errorf("a batch starts with %d", tag)
		}
		if _, err := io.ReadFull(r, head[:12]); err != nil {
			return whole, err
		}
		size := int64(13)
		keys.Reset()
		sizes = sizes[:0]
		cleared := false
		for range binary.LittleEndian.Uint32(head[:]) {
			tag, err := r.ReadByte()
			if err != nil {
				return whole, err
			}
			switch tag {
			case 2:
				if _, err := io.ReadFull(r, head[:20]); err != nil {
					return whole, err
				}
				n, value := int(binary.LittleEndian.Uint16(head[10:])), int64(binary.LittleEndian.Uint32(head[16:]))
				if _, err := io.CopyN(&keys, r, int64(n)); err != nil {
					return whole, err
				}
				if _, err := io.CopyN(io.Discard, r, value); err != nil {
					return whole, err
				}
				sizes = append(sizes, n)
				size += 21 + int64(n) + value
			case 4:
				if _, err := io.ReadFull(r, head[:8]); err != nil {
					return whole, err
				}
				cleared = true
				size += 9
			default:
				return whole, fmt.Errorf("a batch has an item of kind %d", tag)
			}
		}
		if _, err := io.ReadFull(r, head[:13]); err != nil {
			return whole, err
		}
		if head[0] != 3 || string(head[9:13]) != "FJL\x03" {
			return whole, errors.New("a batch has no end")
		}
		if cleared {
			return whole, errCleared
		}
		whole += size + 13
		for _, n := range sizes {
			key(keys.Next(n))
		}
	}
}
