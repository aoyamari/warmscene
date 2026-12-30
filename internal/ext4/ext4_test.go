package ext4

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const marked = 16

// mark fills a block so that it says which file and which block of it it is.
func mark(file, block uint32, size int) []byte {
	b := make([]byte, size)
	rand.New(rand.NewSource(int64(file)<<32 | int64(block))).Read(b)
	copy(b, "warm")
	binary.LittleEndian.PutUint32(b[4:], file)
	binary.LittleEndian.PutUint32(b[8:], block)
	return b
}

func need(t *testing.T, tools ...string) {
	for _, x := range tools {
		if _, err := exec.LookPath(x); err != nil {
			t.Skipf("%s is not here", x)
		}
	}
}

func run(t *testing.T, name string, a ...string) string {
	t.Helper()
	out, err := exec.Command(name, a...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, a, err, out)
	}
	return string(out)
}

// tree makes files whose every block is marked, and gives their paths by number.
func tree(t *testing.T, dir string, size int) map[uint32]string {
	paths := map[uint32]string{}
	put := func(number uint32, path string, blocks ...uint32) {
		paths[number] = "/" + path
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(full)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		for _, b := range blocks {
			if _, err := f.WriteAt(mark(number, b, size), int64(b)*int64(size)); err != nil {
				t.Fatal(err)
			}
		}
	}
	all := func(n uint32) (out []uint32) {
		for i := range n {
			out = append(out, i)
		}
		return out
	}
	put(1, "one", 0)
	put(2, "a/b/c/deep", all(5)...)
	put(3, "big", all(3000)...)
	put(4, "holes", 0, 11, 12, 13, 300, 1100, 2000)
	for i := range uint32(400) { // enough names to make the directory need several blocks
		put(100+i, fmt.Sprintf("many/a-rather-long-name-so-that-the-directory-grows-%03d", i), 0)
	}
	os.Symlink("one", filepath.Join(dir, "short"))
	os.Symlink(strings.Repeat("x", 200), filepath.Join(dir, "long"))
	return paths
}

// agrees holds the owner of every block against the marks in the blocks, and against debugfs.
func agrees(t *testing.T, img string, paths map[uint32]string) *FS {
	t.Helper()
	f, err := os.Open(img)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	info, _ := f.Stat()
	fs, err := Open(f, uint64(info.Size()))
	if err != nil {
		t.Fatal(err)
	}
	size, found := fs.BlockSize, 0
	for b := uint64(0); b < fs.Blocks; b++ {
		raw, err := fs.block(b)
		if err != nil {
			t.Fatal(err)
		}
		if string(raw[:4]) != "warm" {
			continue
		}
		found++
		file, block := binary.LittleEndian.Uint32(raw[4:]), binary.LittleEndian.Uint32(raw[8:])
		o := fs.Owners(b*size, size)
		if len(o) != 1 || o[0].Kind != KindData || o[0].Block != uint64(block) || len(o[0].Inode.Paths) == 0 || o[0].Inode.Paths[0] != paths[file] {
			t.Fatalf("block %d is block %d of %s, not %+v", b, block, paths[file], o)
		}
	}
	if found < 3000+400 {
		t.Fatalf("only %d marked blocks", found)
	}

	var ask strings.Builder
	for b := fs.first; b < fs.Blocks; b += 200 {
		ask.WriteString("icheck")
		for i := b; i < min(b+200, fs.Blocks); i++ {
			ask.WriteString(" " + strconv.FormatUint(i, 10))
		}
		ask.WriteString("\n")
	}
	cmd := exec.Command("debugfs", "-f", "-", img)
	cmd.Stdin = strings.NewReader(ask.String())
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, line := range strings.Split(string(out), "\n") {
		number, inode, ok := strings.Cut(line, "\t")
		b, err := strconv.ParseUint(number, 10, 64)
		if !ok || err != nil {
			continue
		}
		want, _ := strconv.ParseUint(inode, 10, 32) // 0 for "<block not found>"
		var got uint64
		if o := fs.owner(b); o.Inode != nil {
			got = uint64(o.Inode.Number)
		}
		if got != want {
			t.Fatalf("block %d: inode %d, debugfs says %d (%s)", b, got, want, fs.owner(b).Kind)
		}
		checked++
	}
	if uint64(checked) != fs.Blocks-fs.first {
		t.Fatalf("debugfs answered for %d of %d blocks", checked, fs.Blocks-fs.first)
	}
	return fs
}

func TestOwners(t *testing.T) {
	need(t, "mke2fs", "debugfs")
	for _, c := range []struct {
		size     int
		features string
	}{
		{4096, "has_journal"}, {2048, "has_journal"}, {1024, "has_journal"},
		{4096, "^extent,^64bit,^metadata_csum"}, {1024, "^extent,^64bit"},
		{1024, "meta_bg,^resize_inode"}, {4096, "^flex_bg,^sparse_super,^resize_inode"}, {4096, "sparse_super2"},
	} {
		t.Run(fmt.Sprintf("%d/%s", c.size, c.features), func(t *testing.T) {
			dir, img := t.TempDir(), filepath.Join(t.TempDir(), "img")
			paths := tree(t, dir, c.size)
			run(t, "mke2fs", "-q", "-t", "ext4", "-b", strconv.Itoa(c.size), "-O", c.features, "-d", dir, img, "160M")
			fs := agrees(t, img, paths)
			if fs.Replayed != 0 {
				t.Fatal("there was nothing to replay")
			}
		})
	}
}

// A file that is only in the journal is found, and the answer is the one e2fsck gives once it has replayed it.
func TestReplay(t *testing.T) {
	need(t, "mke2fs", "debugfs", "e2fsck")
	for _, version := range []string{"-c -v 3", "-v 1", ""} {
		t.Run("journal "+version, func(t *testing.T) {
			dir, base := t.TempDir(), t.TempDir()
			paths := tree(t, dir, 4096)
			before, after := filepath.Join(base, "before"), filepath.Join(base, "after")
			run(t, "mke2fs", "-q", "-t", "ext4", "-b", "4096", "-O", "^metadata_csum", "-d", dir, before, "160M")
			old, err := os.ReadFile(before)
			if err != nil {
				t.Fatal(err)
			}
			// Make the change on a copy, then put what changed, metadata only, in the journal of the original.
			if err := os.WriteFile(after, old, 0o600); err != nil {
				t.Fatal(err)
			}
			extra := filepath.Join(base, "extra")
			var body []byte
			for i := range uint32(20) {
				body = append(body, mark(77, i, 4096)...)
			}
			os.WriteFile(extra, body, 0o600)
			run(t, "debugfs", "-w", "-R", "write "+extra+" fresh", after)
			paths[77] = "/fresh"
			now, _ := os.ReadFile(after)
			script, img := "jo "+strings.Join(strings.Fields(strings.ReplaceAll(version, "-v 1", "")), " ")+"\n", append([]byte(nil), old...)
			changed := 0
			for b := 0; b*4096 < len(old); b++ {
				x, y := old[b*4096:(b+1)*4096], now[b*4096:(b+1)*4096]
				if bytes.Equal(x, y) {
					continue
				}
				if string(y[:4]) == "warm" { // data goes straight to its place, as in data=ordered
					copy(img[b*4096:], y)
					continue
				}
				part := filepath.Join(base, fmt.Sprintf("b%d", b))
				os.WriteFile(part, y, 0o600)
				script += fmt.Sprintf("jw -b %d %s\n", b, part)
				changed++
			}
			script += "jc\n"
			torn := filepath.Join(base, "torn")
			os.WriteFile(torn, img, 0o600)
			cmd := exec.Command("debugfs", "-w", "-f", "-", torn)
			cmd.Stdin = strings.NewReader(script)
			if out, err := cmd.CombinedOutput(); err != nil || strings.Contains(string(out), "nvalid") {
				t.Fatalf("%v %s", err, out)
			}

			f, _ := os.Open(torn)
			defer f.Close()
			fs, err := Open(f, uint64(len(old)))
			if err != nil {
				t.Fatal(err)
			}
			if fs.Replayed == 0 || changed == 0 {
				t.Fatalf("replayed %d of %d blocks", fs.Replayed, changed)
			}
			seen := 0
			for b := uint64(0); b < fs.Blocks; b++ {
				if raw := img[b*4096:]; string(raw[:4]) == "warm" && binary.LittleEndian.Uint32(raw[4:]) == 77 {
					o := fs.owner(b)
					if o.Inode == nil || o.Inode.Paths[0] != "/fresh" || o.Block != uint64(binary.LittleEndian.Uint32(raw[8:])) {
						t.Fatalf("block %d: %+v", b, o)
					}
					seen++
				}
			}
			if seen != 20 {
				t.Fatalf("%d of 20 blocks", seen)
			}
			exec.Command("e2fsck", "-fy", torn).Run()
			agrees(t, torn, paths)
		})
	}
}

func TestRefuses(t *testing.T) {
	need(t, "mke2fs")
	img := filepath.Join(t.TempDir(), "img")
	for _, features := range []string{"bigalloc", "inline_data"} {
		run(t, "mke2fs", "-q", "-F", "-t", "ext4", "-O", features, img, "64M")
		f, _ := os.Open(img)
		if _, err := Open(f, 64<<20); err == nil {
			t.Errorf("%s was not refused", features)
		}
		f.Close()
	}
	for _, size := range []uint64{0, 512, 1 << 20} {
		if _, err := Open(bytes.NewReader(make([]byte, size)), size); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%d bytes of zeros: %v", size, err)
		}
	}
	// A disk that cannot be read is no sign of another filesystem.
	damaged := errors.New("damaged")
	if _, err := Open(fails{damaged}, 1<<20); !errors.Is(err, damaged) || errors.Is(err, ErrUnsupported) {
		t.Errorf("a disk that cannot be read: %v", err)
	}
}

type fails struct{ err error }

func (f fails) ReadAt([]byte, int64) (int, error) { return 0, f.err }
