package verify_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aoyamari/warmscene/internal/chain"
	"github.com/aoyamari/warmscene/internal/evidence"
	"github.com/aoyamari/warmscene/internal/pool"
	"github.com/aoyamari/warmscene/internal/pooltest"
	"github.com/aoyamari/warmscene/internal/scene"
	"github.com/aoyamari/warmscene/internal/verify"
)

// points is a worker with three points of a small machine that runs no kernel anyone knows.
type points struct {
	path   string
	chains map[string]*chain.Point
}

func (p points) Points(ids []string, _ *scene.Timer) (map[string]*chain.Point, scene.Store, error) {
	store, err := pool.Open(p.path)
	return p.chains, store, err
}

const pages = 900 // of memory, and as many blocks of each disk

func incident(t *testing.T) (scene.Source, evidence.Order) {
	t.Helper()
	random := rand.New(rand.NewPCG(5, 6))
	m := pooltest.New(t)
	write := func(share int) (out []pooltest.Page) {
		for n := range uint64(pages) {
			if random.IntN(share) == 0 {
				out = append(out, pooltest.Page{Number: n, Fill: byte(random.IntN(4))})
			}
		}
		return out
	}
	source := points{m.Path, map[string]*chain.Point{}}
	order := evidence.Order{Machine: "test", Folder: filepath.Join(t.TempDir(), "evidence"), Points: map[string]evidence.About{}, Say: t.Logf}
	for i := range 3 {
		m.Memory(string(rune('a'+i)), write(2+i*8)...)
		m.Disk(string(rune('p'+i)), write(3+i*8)...)
		if i == 0 {
			m.Disk("x", write(2)...)
		}
		id := string(rune('A' + i))
		m.State(id, []byte("a state of no known kind, of point "+id))
		order.Points[id] = evidence.About{Name: "point " + id}
		source.chains[id] = &chain.Point{ID: id, Ready: true, CPUs: 1, Memory: []chain.Region{{Size: pages * 4096, Layers: strings.Split("abc"[:i+1], "")}},
			Disks: []chain.Disk{{Name: "boot", Size: pages * 4096, Layers: strings.Split("pqr"[:i+1], "")}, {Name: "data", Size: pages * 4096, Layers: []string{"x"}}}}
	}
	return source, order
}

func sealed(t *testing.T) *evidence.Dir {
	t.Helper()
	d, err := evidence.Seal(incident(t))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// Whenever a sealing is stopped, nothing of it is left.
func TestStopped(t *testing.T) {
	source, order := incident(t)
	for after := range 5 {
		ctx, stop := context.WithCancel(t.Context())
		said := 0
		order.Context, order.Say = ctx, func(string, ...any) {
			if said++; said == after {
				stop()
			}
		}
		if after == 0 {
			stop()
		}
		if _, err := evidence.Seal(source, order); !errors.Is(err, context.Canceled) {
			t.Errorf("stopped after %d steps: %v", after, err)
		}
		if left, err := os.ReadDir(filepath.Dir(order.Folder)); err != nil || len(left) > 0 {
			t.Errorf("stopped after %d steps: %v is left, %v", after, left, err)
		}
		stop()
	}
	order.Context = t.Context()
	if _, err := evidence.Seal(source, order); err != nil {
		t.Error(err)
	}
}

func TestAccepts(t *testing.T) {
	d := sealed(t)
	r := verify.Folder(d.Path, d.Seal)
	if !r.Accepted() {
		t.Fatal(r.Problems)
	}
	if r.Points != 3 || r.Files != 3+7+2 || r.Pages == 0 || r.Blocks == 0 {
		t.Errorf("%+v", r)
	}
	if r = verify.Folder(d.Path, strings.Repeat("0", 64)); r.Accepted() {
		t.Error("accepted with another seal")
	}
	if r = verify.Folder(d.Path, ""); r.Accepted() {
		t.Error("accepted without a seal")
	}
	if _, err := evidence.Open(d.Path); err != nil {
		t.Error(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(d.Path, link); err != nil {
		t.Fatal(err)
	}
	if r = verify.Folder(link, d.Seal); !r.Accepted() {
		t.Error(r.Problems)
	}
}

func TestOpenRefusesAFileWithoutASum(t *testing.T) {
	d := sealed(t)
	b := []byte(`{"format":"warmscene-evidence/1","files":{"points/P0.state":null}}`)
	if err := os.WriteFile(filepath.Join(d.Path, "manifest.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := evidence.Open(d.Path); err == nil {
		t.Error("opened it")
	}
	if r := verify.Folder(d.Path, hashOf(b)); r.Accepted() {
		t.Error("accepted it")
	}
}

func hashOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func files(t *testing.T, path string) (out []string) {
	t.Helper()
	if err := filepath.WalkDir(path, func(at string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			out = append(out, at)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// change gives a file other bytes for as long as a function runs.
func change(t *testing.T, path string, do func([]byte) []byte, then func()) {
	t.Helper()
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, do([]byte(string(old))), 0o600); err != nil {
		t.Fatal(err)
	}
	then()
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestOneByte changes a single byte, in many places of every file there is.
func TestOneByte(t *testing.T) {
	d := sealed(t)
	random := rand.New(rand.NewPCG(7, 8))
	tried := 0
	for _, path := range files(t, d.Path) {
		for range 12 {
			tried++
			change(t, path, func(b []byte) []byte { b[random.IntN(len(b))] ^= byte(1 + random.IntN(255)); return b }, func() {
				if r := verify.Folder(d.Path, d.Seal); r.Accepted() {
					t.Errorf("accepted with another byte in %s", path)
				}
			})
		}
		for name, do := range map[string]func([]byte) []byte{
			"longer":  func(b []byte) []byte { return append(b, 0) },
			"shorter": func(b []byte) []byte { return b[:len(b)-1] },
			"empty":   func([]byte) []byte { return nil },
		} {
			change(t, path, do, func() {
				if r := verify.Folder(d.Path, d.Seal); r.Accepted() {
					t.Errorf("accepted with a %s %s", name, path)
				}
			})
		}
	}
	if r := verify.Folder(d.Path, d.Seal); !r.Accepted() || tried < 12*12 {
		t.Fatalf("%d tries, and at the end %v", tried, r.Problems)
	}
}

func TestOtherFiles(t *testing.T) {
	d := sealed(t)
	extra := filepath.Join(d.Path, "layers", "extra")
	if err := os.WriteFile(extra, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if verify.Folder(d.Path, d.Seal).Accepted() {
		t.Error("accepted a file that was not sealed")
	}
	os.Remove(extra)
	state := filepath.Join(d.Path, "points", "P1.state")
	if err := os.Rename(state, state+".away"); err != nil {
		t.Fatal(err)
	}
	if verify.Folder(d.Path, d.Seal).Accepted() {
		t.Error("accepted without a file")
	}
	if err := os.Symlink(state+".away", state); err != nil {
		t.Fatal(err)
	}
	if verify.Folder(d.Path, d.Seal).Accepted() {
		t.Error("accepted a link in the place of a file")
	}
}

// resealed lists the files of a folder anew, as someone would who can change the evidence and wants it to hold
// together, and gives the seal the folder has then.
func resealed(t *testing.T, path string) string {
	t.Helper()
	name := filepath.Join(path, "manifest.json")
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var m evidence.Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for file, f := range m.Files {
		b, err := os.ReadFile(filepath.Join(path, file))
		if err != nil {
			t.Fatal(err)
		}
		f.Size, f.SHA256 = int64(len(b)), hashOf(b)
	}
	if b, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return hashOf(b)
}

// TestInside shows that the later steps find a change by themselves: every file is listed with the hash it has now,
// and the seal is of the new list, and still the layers don't give the content, or the content not the changes.
func TestInside(t *testing.T) {
	cases := map[string]struct {
		file string
		do   func([]byte) []byte
		want string
	}{
		"a byte of memory":   {"layers/000-memory", func(b []byte) []byte { b[4096*3+5] ^= 1; return b }, "does not hold what was sealed"},
		"a byte of a disk":   {"layers/001-disk", func(b []byte) []byte { b[4096*3+5] ^= 1; return b }, "does not hold what was sealed"},
		"the place of a run": {"layers/000-memory", func(b []byte) []byte { b[len(b)-48] ^= 16; return b }, ""},
		"a hash among the changes": {"changes/P0-P1.json", func(b []byte) []byte {
			at := strings.Index(string(b), `"after":"`) + 9
			b[at] = map[bool]byte{true: '1', false: '0'}[b[at] == '0']
			return b
		}, "changes that were sealed"},
		"a change left out": {"changes/P1-P2.json", func(b []byte) []byte {
			var c map[string]any
			if json.Unmarshal(b, &c) != nil {
				return nil
			}
			c["pages"] = c["pages"].([]any)[1:]
			b, _ = json.Marshal(c)
			return b
		}, "changes that were sealed"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			d := sealed(t)
			path := filepath.Join(d.Path, c.file)
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, c.do(b), 0o600); err != nil {
				t.Fatal(err)
			}
			r := verify.Folder(d.Path, resealed(t, d.Path))
			if r.Accepted() || !strings.Contains(strings.Join(r.Problems, "\n"), c.want) {
				t.Errorf("%v", r.Problems)
			}
			if r = verify.Folder(d.Path, d.Seal); !strings.Contains(strings.Join(r.Problems, "\n"), "the seal is of another manifest") {
				t.Errorf("the seal did not notice: %v", r.Problems)
			}
		})
	}
}

// TestAlone keeps the verifier apart: its own files import nothing but the standard library.
func TestAlone(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil || len(names) < 2 {
		t.Fatal(names, err)
	}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range f.Imports {
			if strings.Contains(x.Path.Value, ".") {
				t.Errorf("%s imports %s", name, x.Path.Value)
			}
		}
	}
}
