package chain

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var le = binary.LittleEndian

// batch writes one batch the way fjall 3.1 does. A key that starts with "!" stands for a kind that was cleared.
func batch(keys ...string) []byte {
	b := le.AppendUint64(le.AppendUint32([]byte{1}, uint32(len(keys))), 7)
	for _, key := range keys {
		if key[0] == '!' {
			b = le.AppendUint64(append(b, 4), 3)
			continue
		}
		value := bytes.Repeat([]byte{1}, len(key)*100)
		b = append(b, 2, 0, 1)
		b = le.AppendUint16(le.AppendUint64(b, 54), uint16(len(key)))
		b = le.AppendUint32(le.AppendUint32(b, uint32(2*len(value))), uint32(len(value)))
		b = append(append(b, key...), value...)
	}
	return append(le.AppendUint64(append(b, 3), 0x0102030405060708), "FJL\x03"...)
}

func TestFollow(t *testing.T) {
	b := slices.Concat(batch("one", "two"), batch(), batch("three"))
	for name, x := range map[string]struct {
		more []byte
		ok   bool
	}{
		"the end of the file":      {nil, true},
		"zeros":                    {make([]byte, 100), true},
		"half a batch":             {batch("four", "five")[:300], false},
		"half a batch, then zeros": {append(batch("four", "five")[:300], make([]byte, 5000)...), false},
		"something else":           {[]byte("something else"), false},
		"a kind cleared":           {batch("four", "!"), false},
		"an end that is not one":   {slices.Concat(batch("four")[:len(batch("four"))-1], []byte{4}), false},
		"more items than it says":  {slices.Concat([]byte{1, 1}, batch("four", "five")[2:]), false},
	} {
		var keys []string
		n, err := follow(bytes.NewReader(slices.Concat(b, x.more)), func(k []byte) { keys = append(keys, string(k)) })
		if n != int64(len(b)) || (err == nil) != x.ok || strings.Join(keys, " ") != "one two three" {
			t.Errorf("%s: %d of %d bytes, keys %v, %v", name, n, len(b), keys, err)
		}
	}
	if _, err := follow(bytes.NewReader(batch("!")), nil); !errors.Is(err, errCleared) {
		t.Error(err)
	}
}

func TestJournals(t *testing.T) {
	store := t.TempDir()
	for _, name := range []string{"10.jnl", "9.jnl", "11.jnl", "lock", "x.jnl", "12.jnl.new"} {
		add(t, store, name, batch("a"))
	}
	files, err := journals(store)
	var numbers []uint64
	for _, j := range files {
		numbers = append(numbers, j.Number)
	}
	if err != nil || !slices.Equal(numbers, []uint64{9, 10, 11}) {
		t.Error(numbers, err)
	}
}

func TestKept(t *testing.T) {
	const id, disk = "m-1.p-1", "d-9"
	first := slices.Concat(batch(id, disk), batch("other"))
	for name, x := range map[string]struct {
		then func(t *testing.T, store string)
		want bool
	}{
		"nothing since":         {func(*testing.T, string) {}, true},
		"other changes":         {func(t *testing.T, s string) { add(t, s, "0.jnl", batch("m-1.p-2", "d-8"), batch("other")) }, true},
		"a change of the point": {func(t *testing.T, s string) { add(t, s, "0.jnl", batch("other", id), batch("other")) }, false},
		"a change of its disk":  {func(t *testing.T, s string) { add(t, s, "0.jnl", batch(disk+"\x00")) }, false},
		"a kind cleared":        {func(t *testing.T, s string) { add(t, s, "0.jnl", batch("!")) }, false},
		"half a batch":          {func(t *testing.T, s string) { add(t, s, "0.jnl", batch("other")[:50]) }, false},
		"a next journal":        {func(t *testing.T, s string) { add(t, s, "1.jnl", batch("other"), make([]byte, 1<<20)) }, true},
		"the point in a next journal": {func(t *testing.T, s string) {
			add(t, s, "1.jnl", batch("other"))
			add(t, s, "2.jnl", batch(id), make([]byte, 1<<20))
		}, false},
		"the journal let go of": {func(t *testing.T, s string) {
			add(t, s, "1.jnl", batch("other"))
			os.Remove(filepath.Join(s, "0.jnl"))
		}, false},
		"another journal in its place": {func(t *testing.T, s string) {
			add(t, s, "new", first)
			if err := os.Rename(filepath.Join(s, "new"), filepath.Join(s, "0.jnl")); err != nil {
				t.Fatal(err)
			}
		}, false},
		"a shorter journal": {func(t *testing.T, s string) { os.Truncate(filepath.Join(s, "0.jnl"), 10) }, false},
		"another store": {func(t *testing.T, s string) {
			os.Rename(s, s+".old")
			os.Mkdir(s, 0o700)
			if err := os.Rename(filepath.Join(s+".old", "0.jnl"), filepath.Join(s, "0.jnl")); err != nil {
				t.Fatal(err)
			}
		}, false},
		"a folder others can write to": {func(t *testing.T, s string) { os.Chmod(keptIn, 0o770) }, false},
		"a damaged answer": {func(t *testing.T, s string) {
			os.WriteFile(keptFile(filepath.Dir(s), id), []byte("{"), 0o600)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			record := t.TempDir()
			keptIn = filepath.Join(t.TempDir(), "kept")
			store := filepath.Join(record, rowsStore)
			os.Mkdir(store, 0o700)
			add(t, store, "0.jnl", first)
			files, err := journals(store)
			if err != nil || len(files) != 1 {
				t.Fatal(files, err)
			}
			at, err := inode(store)
			if err != nil {
				t.Fatal(err)
			}
			p := point("a b | x")
			p.ID, p.Ready, p.Disks[0].ID, p.Places = id, true, disk, []int64{1 << 26}
			keep(record, at, files[0], first, map[string]*Point{id: p})

			x.then(t, store)
			got := recall(record, []string{id})
			if (got != nil) != x.want {
				t.Fatalf("kept %v, want %v", got != nil, x.want)
			}
			if got != nil && (len(got[id].Places) != 1 || got[id].Disks[0].ID != disk) {
				t.Errorf("%+v", got[id])
			}
			if recall(record, []string{id, "never read"}) != nil {
				t.Error("gave an answer that was never read")
			}
		})
	}
}

// add writes to the end of a journal, or makes one.
func add(t *testing.T, store, name string, parts ...[]byte) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(store, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(slices.Concat(parts...)); err != nil {
		t.Fatal(err)
	}
}
