package verify_test

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aoyamari/warmscene/internal/evidence"
	"github.com/aoyamari/warmscene/internal/scene"
	"github.com/aoyamari/warmscene/internal/verify"
)

// A folder that was in order when it was checked, and is changed before it is used. The bytes that are used are the ones
// that were hashed, or nothing is made of them.

func must(t *testing.T, errs ...error) {
	t.Helper()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}

// other gives bytes that are as long, and make a layer that is in order too.
func other(b []byte) []byte {
	b = []byte(string(b))
	b[4096*3+5] ^= 1
	return b
}

const layerFile, stateFile, changesFile = "layers/000-memory", "points/P1.state", "changes/P0-P1.json"

// laters are changes to a folder after which it still has what was checked, for whoever has its files open.
var laters = map[string]func(t *testing.T, path string){
	"nothing": func(*testing.T, string) {},
	"another folder in its place": func(t *testing.T, path string) {
		elsewhere := path + ".away"
		must(t, os.Rename(path, elsewhere), os.CopyFS(path, os.DirFS(elsewhere)))
		b, err := os.ReadFile(filepath.Join(path, layerFile))
		must(t, err, os.WriteFile(filepath.Join(path, layerFile), other(b), 0o600))
		must(t, os.WriteFile(filepath.Join(path, stateFile), []byte("of another program"), 0o600))
	},
	"another file in the place of a layer": func(t *testing.T, path string) {
		b, err := os.ReadFile(filepath.Join(path, layerFile))
		must(t, err, os.WriteFile(path+".new", other(b), 0o600), os.Rename(path+".new", filepath.Join(path, layerFile)))
	},
	"another file in the place of a state": func(t *testing.T, path string) {
		must(t, os.WriteFile(path+".new", []byte("of another program"), 0o600), os.Rename(path+".new", filepath.Join(path, stateFile)))
	},
	"a link in the place of a layer and a state": func(t *testing.T, path string) {
		outside := path + ".outside"
		must(t, os.WriteFile(outside, []byte("of another program"), 0o600))
		for _, file := range []string{layerFile, stateFile} {
			must(t, os.Remove(filepath.Join(path, file)), os.Symlink(outside, filepath.Join(path, file)))
		}
	},
	"no files anymore": func(t *testing.T, path string) { must(t, os.RemoveAll(path)) },
}

// opened reads all there is to read of the points B and C of an open folder, as one hash.
func opened(t *testing.T, d *evidence.Dir) (string, error) {
	t.Helper()
	h := sha256.New()
	points, store, err := d.Points([]string{"B", "C"}, nil)
	if err != nil {
		return "", err
	}
	defer store.Close()
	for _, id := range []string{"B", "C"} {
		state, err := store.State(id)
		if err != nil {
			return "", err
		}
		h.Write(state)
		for _, r := range points[id].Memory {
			x, err := store.Memory(r.At, r.Size, r.Layers)
			if err != nil {
				return "", err
			}
			all := make([]byte, r.Size)
			if _, err := x.ReadAt(all, 0); err != nil {
				return "", err
			}
			h.Write(all)
		}
	}
	return hashOf(h.Sum(nil)), nil
}

func TestChangedLater(t *testing.T) {
	for name, harm := range laters {
		t.Run(name, func(t *testing.T) {
			d := sealed(t)
			want, err := opened(t, d)
			must(t, err)
			for _, how := range []string{"opened", "verified"} {
				copied := filepath.Join(t.TempDir(), "evidence")
				must(t, os.CopyFS(copied, os.DirFS(d.Path)))
				if how == "verified" {
					if r := verify.Interrupted(copied, d.Seal, func() { harm(t, copied) }); !r.Accepted() || r.Pages == 0 {
						t.Errorf("verified something else than it checked: %v", r.Problems)
					}
					continue
				}
				x, err := evidence.Open(copied)
				must(t, err)
				defer x.Close()
				harm(t, copied)
				if got, err := opened(t, x); err != nil || got != want {
					t.Errorf("used something else than it checked: %v", err)
				}
			}
		})
	}
}

// Whoever has a file open can write to it at any time. That is noticed where it matters, and the bytes are not used.
func TestWrittenToLater(t *testing.T) {
	for _, file := range []string{layerFile, "layers/001-disk", stateFile, changesFile} {
		for _, how := range []string{"another byte in every page", "cut short"} {
			t.Run(how+" "+filepath.Base(file), func(t *testing.T) {
				d := sealed(t)
				harm := func(path string) {
					f, err := os.OpenFile(filepath.Join(path, file), os.O_RDWR, 0)
					must(t, err)
					defer f.Close()
					if how == "cut short" {
						must(t, f.Truncate(5))
						return
					}
					b, err := os.ReadFile(f.Name())
					must(t, err)
					for i := 0; i < len(b); i += 4096 {
						b[i] ^= 1
					}
					_, err = f.WriteAt(b, 0)
					must(t, err)
				}
				copied := filepath.Join(t.TempDir(), "evidence")
				must(t, os.CopyFS(copied, os.DirFS(d.Path)))
				r := verify.Interrupted(copied, d.Seal, func() { harm(copied) })
				if said := strings.Join(r.Problems, "\n"); file != stateFile && !strings.Contains(said, file+" was changed while it was being checked") {
					t.Errorf("verified it: %q", said)
				}

				x, err := evidence.Open(d.Path)
				must(t, err)
				defer x.Close()
				harm(d.Path)
				if file == changesFile { // only the verifier reads it
					return
				}
				_, err = scene.Compare(x, "A", "B")
				if err == nil || !strings.Contains(err.Error(), "was changed while it was in use: "+file) {
					t.Errorf("compared it: %v", err)
				}
			})
		}
	}
}

// What a folder may have in it is the same for both readers.
func TestSamePolicy(t *testing.T) {
	for name, c := range map[string]struct {
		harm func(t *testing.T, path string)
		good bool
		want string // of both
	}{
		"as it was sealed": {func(*testing.T, string) {}, true, ""},
		"a copy": {func(t *testing.T, path string) {
			must(t, os.CopyFS(path+".copy", os.DirFS(path)), os.RemoveAll(path), os.Rename(path+".copy", path))
		}, true, ""},
		"a layer with a name outside": {func(t *testing.T, path string) {
			must(t, os.Link(filepath.Join(path, layerFile), path+".outside"))
		}, false, layerFile + " is a hard link"},
		"a state with a name outside": {func(t *testing.T, path string) {
			must(t, os.Link(filepath.Join(path, stateFile), path+".outside"))
		}, false, stateFile + " is a hard link"},
		"a comparison with a name outside": {func(t *testing.T, path string) {
			must(t, os.Link(filepath.Join(path, changesFile), path+".outside"))
		}, false, changesFile + " is a hard link"},
		"a manifest with a name outside": {func(t *testing.T, path string) {
			must(t, os.Link(filepath.Join(path, "manifest.json"), path+".outside"))
		}, false, "manifest.json is a hard link"},
		"two names in the folder": {func(t *testing.T, path string) {
			must(t, os.Remove(filepath.Join(path, "points/P1.state")), os.Link(filepath.Join(path, "points/P0.state"), filepath.Join(path, "points/P1.state")))
		}, false, " is a hard link"},
		"a file nobody listed": {func(t *testing.T, path string) {
			must(t, os.WriteFile(filepath.Join(path, "layers", "more"), []byte("x"), 0o600))
		}, false, "layers/more was not sealed"},
		"a file nobody listed, at the top": {func(t *testing.T, path string) {
			must(t, os.WriteFile(filepath.Join(path, "README"), nil, 0o600))
		}, false, "README was not sealed"},
		"a file too few": {func(t *testing.T, path string) {
			must(t, os.Remove(filepath.Join(path, stateFile)))
		}, false, stateFile + " is missing"},
	} {
		t.Run(name, func(t *testing.T) {
			d := sealed(t)
			seal := d.Seal
			c.harm(t, d.Path)
			if name == "two names in the folder" { // so that nothing else is wrong with it
				seal = resealed(t, d.Path)
			}
			r := verify.Folder(d.Path, seal)
			if said := strings.Join(r.Problems, "\n"); r.Accepted() != c.good || !strings.Contains(said, c.want) {
				t.Errorf("verify: %q", said)
			}
			x, err := evidence.Open(d.Path)
			if (err == nil) != c.good || err != nil && !strings.Contains(err.Error(), c.want) {
				t.Errorf("open: %v", err)
			}
			if err == nil {
				must(t, x.Close())
			}
		})
	}
}

// Once the folder is not what the manifest lists, nothing in it is looked at. The layer would be told as changed.
func TestStopsAtTheInventory(t *testing.T) {
	d := sealed(t)
	b, err := os.ReadFile(filepath.Join(d.Path, layerFile))
	must(t, err, os.WriteFile(filepath.Join(d.Path, layerFile), other(b), 0o600))
	if r := verify.Folder(d.Path, d.Seal); len(r.Problems) != 1 || r.Problems[0] != layerFile+" was changed" {
		t.Errorf("without a file too many: %q", r.Problems)
	}
	must(t, os.WriteFile(filepath.Join(d.Path, "layers", "more"), []byte("x"), 0o600))
	if r := verify.Folder(d.Path, d.Seal); len(r.Problems) != 1 || r.Problems[0] != "layers/more was not sealed" {
		t.Errorf("with one: %q", r.Problems)
	}
	if _, err := evidence.Open(d.Path); err == nil || !strings.Contains(err.Error(), "layers/more was not sealed") || strings.Contains(err.Error(), layerFile) {
		t.Errorf("with one: %v", err)
	}
}
