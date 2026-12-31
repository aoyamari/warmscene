package evidence

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"syscall"
)

// partBytes is how much of a file has a sum of its own: a page, because that is what is read most often.
const partBytes = 4096

// kept is a file of the evidence, opened once and for as long as the evidence is.
//
// Its hash and the sums of its parts are of the same bytes, read in one pass or written in one. Every read after that is
// held against the sums of the parts. So what is used is what was hashed, or there is an error, and it makes no
// difference that someone can write to the file in the meantime, or puts another in its place.
type kept struct {
	name  string
	file  *os.File
	size  int64
	hash  string
	parts [][sha256.Size]byte
}

// plain opens a file of the folder that is one, and neither a link nor another name of a file that is somewhere else.
// What it is, is asked of the open file: a name can lead to another file the next time.
func plain(root *os.Root, name string) (*os.File, error) {
	if !fs.ValidPath(name) {
		return nil, fmt.Errorf("the evidence names a file outside its folder: %s", name)
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0) // so that opening a pipe does not wait for a writer
	if err != nil {
		return nil, err
	}
	if err := single(root, name, f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func single(root *os.Root, name string, f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("the evidence was changed: %s is not a plain file", name)
	}
	if of, ok := info.Sys().(*syscall.Stat_t); !ok || uint64(of.Nlink) > 1 {
		return fmt.Errorf("the evidence was changed: %s is a hard link, a file that has another name too", name)
	}
	named, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !os.SameFile(info, named) { // the name is of a link, and that was followed
		return fmt.Errorf("the evidence was changed: %s is not a plain file", name)
	}
	return nil
}

// keep hashes an open file from its start.
func keep(name string, f *os.File) (*kept, error) {
	t := newTally()
	if _, err := io.Copy(t, f); err != nil {
		return nil, err
	}
	return t.keep(name, f), nil
}

// ReadAt reads the file and fails if the bytes are not the ones that were hashed.
func (k *kept) ReadAt(out []byte, at int64) (int, error) {
	if at < 0 {
		return 0, fmt.Errorf("%s: a read before the start", k.name)
	}
	if len(out) == 0 {
		return 0, nil
	}
	if at >= k.size {
		return 0, io.EOF
	}
	n := min(int64(len(out)), k.size-at)
	first := at / partBytes
	from, to := first*partBytes, min((at+n+partBytes-1)/partBytes*partBytes, k.size)
	b := out[:n]
	if from != at || to != at+n {
		b = make([]byte, to-from)
	}
	if read, err := k.file.ReadAt(b, from); read < len(b) && !errors.Is(err, io.EOF) {
		return 0, err
	} else if read < len(b) {
		return 0, k.changed()
	}
	for i := int64(0); i*partBytes < int64(len(b)); i++ {
		if sha256.Sum256(b[i*partBytes:min((i+1)*partBytes, int64(len(b)))]) != k.parts[first+i] {
			return 0, k.changed()
		}
	}
	if &b[0] != &out[0] {
		copy(out, b[at-from:])
	}
	if n < int64(len(out)) {
		return int(n), io.EOF
	}
	return int(n), nil
}

func (k *kept) changed() error {
	return fmt.Errorf("the evidence was changed while it was in use: %s", k.name)
}

// Size gives how long the file was when it was hashed.
func (k *kept) Size() int64 { return k.size }

func (k *kept) all() ([]byte, error) {
	b := make([]byte, k.size)
	_, err := k.ReadAt(b, 0)
	return b, err
}

// tally hashes what is written to it, as a whole and part by part.
type tally struct {
	whole hash.Hash
	size  int64
	begun []byte // of the next part
	parts [][sha256.Size]byte
}

func newTally() *tally { return &tally{whole: sha256.New(), begun: make([]byte, 0, partBytes)} }

func (t *tally) Write(b []byte) (int, error) {
	n := len(b)
	t.whole.Write(b)
	t.size += int64(n)
	for len(b) > 0 {
		if len(t.begun) == 0 && len(b) >= partBytes {
			t.parts, b = append(t.parts, sha256.Sum256(b[:partBytes])), b[partBytes:]
			continue
		}
		step := min(partBytes-len(t.begun), len(b))
		t.begun, b = append(t.begun, b[:step]...), b[step:]
		if len(t.begun) == partBytes {
			t.parts, t.begun = append(t.parts, sha256.Sum256(t.begun)), t.begun[:0]
		}
	}
	return n, nil
}

// keep ends the tally. The file has to have the bytes that were written to it.
func (t *tally) keep(name string, f *os.File) *kept {
	if len(t.begun) > 0 {
		t.parts = append(t.parts, sha256.Sum256(t.begun))
	}
	return &kept{name: name, file: f, size: t.size, hash: hex.EncodeToString(t.whole.Sum(nil)), parts: t.parts}
}
