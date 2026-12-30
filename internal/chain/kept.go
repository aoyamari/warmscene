package chain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Reading the whole record is slow, and what it says of a point that is ready hardly ever changes. So the answer is
// kept, with the place in the store's journal up to which it is known to hold. Before it is used again, everything the
// worker has written to the journal since is read. If one change there is of the point or of one of its disks, or if
// anything cannot be followed, the answer is dropped and the whole record is read again.
//
// What is kept are names of layers and places in the pool: no bytes of a machine, and nothing else from the record.
// The folder is in memory and only for the user who runs Warmscene, who is root on a worker.
var keptIn = "/run/warmscene"

const (
	keptForm  = 1 // of the file and of what the reader says
	rowsStore = "state.rows"
)

type kept struct {
	Form    int     `json:"form"`
	Store   uint64  `json:"store"` // the inode of the store's folder
	Journal journal `json:"journal"`
	At      int64   `json:"at"` // in the journal
	Point   *Point  `json:"point"`
}

// keptFile gives the place for the answer of a point, or nothing if the folder is not only ours.
func keptFile(record, id string) string {
	if err := os.Mkdir(keptIn, 0o700); err != nil && !os.IsExist(err) {
		return ""
	}
	info, err := os.Lstat(keptIn)
	if err != nil {
		return ""
	}
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode().Perm()&0o077 != 0 || int(s.Uid) != os.Geteuid() {
		return ""
	}
	if whole, err := filepath.Abs(record); err == nil {
		record = whole
	}
	name := sha256.Sum256([]byte(record + "\x00" + id))
	return filepath.Join(keptIn, hex.EncodeToString(name[:16])+".json")
}

// recall gives the points if there is an answer for every one of them and each still holds.
func recall(record string, ids []string) map[string]*Point {
	out := map[string]*Point{}
	for _, id := range ids {
		file := keptFile(record, id)
		if file == "" {
			return nil
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return nil
		}
		var k kept
		if json.Unmarshal(b, &k) != nil || k.Form != keptForm || k.Point.check(id) != nil || !k.holds(filepath.Join(record, rowsStore)) {
			os.Remove(file)
			return nil
		}
		out[id] = k.Point
	}
	return out
}

// holds reports whether nothing was written about the point since. The worker may be in the middle of a batch, so what
// can't be followed is looked at again before it counts as a no.
func (k *kept) holds(store string) bool {
	about := [][]byte{[]byte(k.Point.ID)}
	for _, d := range k.Point.Disks {
		about = append(about, []byte(d.ID))
	}
	for try := range 4 {
		if try > 0 {
			time.Sleep(20 * time.Millisecond)
		}
		if at, err := inode(store); err != nil || at != k.Store {
			return false
		}
		files, err := journals(store)
		if err != nil {
			return false
		}
		found, touched, whole := false, false, true
		for _, j := range files {
			from := int64(0)
			switch {
			case j.Number < k.Journal.Number:
				continue
			case j.Number == k.Journal.Number:
				if j.Inode != k.Journal.Inode {
					return false
				}
				found, from = true, k.At
			}
			err := followFile(j.path, from, func(key []byte) {
				for _, name := range about {
					touched = touched || bytes.Contains(key, name)
				}
			})
			whole = whole && err == nil
		}
		if !found || touched {
			return false
		}
		if whole {
			return true
		}
	}
	return false
}

func followFile(path string, from int64, key func([]byte)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() < from {
		return io.ErrUnexpectedEOF
	}
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return err
	}
	_, err = follow(f, key)
	return err
}

// keep writes down the answers read from a copy of the record. It is only ever a help, so whatever goes wrong is let go.
func keep(record string, store uint64, last journal, copied []byte, points map[string]*Point) {
	at, _ := follow(bytes.NewReader(copied), func([]byte) {})
	for id, p := range points {
		file := keptFile(record, id)
		if file == "" {
			return
		}
		b, err := json.Marshal(kept{keptForm, store, last, at, p})
		if err != nil {
			return
		}
		f, err := os.CreateTemp(keptIn, ".new-")
		if err != nil {
			return
		}
		_, err = f.Write(b)
		if f.Close() != nil || err != nil || os.Rename(f.Name(), file) != nil {
			os.Remove(f.Name())
			return
		}
	}
}
