package verify_test

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/aoyamari/warmscene/internal/chain"
	"github.com/aoyamari/warmscene/internal/evidence"
	"github.com/aoyamari/warmscene/internal/scene"
	"github.com/aoyamari/warmscene/internal/verify"
)

// Evidence can be made by someone who wants its reader to open another file of the computer it is read on. Every folder
// here holds together otherwise: the sums are of what the names lead to, and the seal is of the manifest there is.

// edited changes the manifest of a folder, lists its files anew, and gives the seal it has then.
func edited(t testing.TB, path string, edit func(*evidence.Manifest)) string {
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
	edit(&m)
	if b, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return hashOf(b)
}

func TestNothingOutside(t *testing.T) {
	link := func(file string) func(*testing.T, string, string) {
		return func(t *testing.T, folder, outside string) {
			if err := os.Rename(filepath.Join(folder, file), outside); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(folder, file)); err != nil {
				t.Fatal(err)
			}
		}
	}
	state := func(name string) func(*testing.T, string, string) {
		return func(t *testing.T, folder, outside string) {
			if err := os.WriteFile(outside, []byte("of another program"), 0o600); err != nil {
				t.Fatal(err)
			}
			if name == "" {
				name = outside
			}
			edited(t, folder, func(m *evidence.Manifest) { m.Points[1].State = name })
		}
	}
	for name, harm := range map[string]func(t *testing.T, folder, outside string){
		"a state with an absolute path":  state(""),
		"a state above the folder":       state("../outside"),
		"a state above, by a way around": state("points/../../outside"),
		"a state that is another file":   state("layers/000-memory"),
		"a state that is a link":         link("points/P1.state"),
		"a layer that is a link":         link("layers/000-memory"),
		"a comparison that is a link":    link("changes/P0-P1.json"),
		"a manifest that is a link":      link("manifest.json"),
		"a folder that is a link":        link("layers"),
		"a link to a file beside it": func(t *testing.T, folder, _ string) {
			if err := os.Remove(filepath.Join(folder, "points", "P1.state")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("P0.state", filepath.Join(folder, "points", "P1.state")); err != nil {
				t.Fatal(err)
			}
		},
		"a link that nothing names": func(t *testing.T, folder, outside string) {
			if err := os.Symlink("/etc/passwd", filepath.Join(folder, "layers", "more")); err != nil {
				t.Fatal(err)
			}
		},
		"a pipe that nothing names": func(t *testing.T, folder, outside string) {
			if err := syscall.Mkfifo(filepath.Join(folder, "layers", "more"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"a comparison above the folder": func(t *testing.T, folder, outside string) {
			b, err := os.ReadFile(filepath.Join(folder, "changes", "P0-P1.json"))
			if err == nil {
				err = os.WriteFile(outside, b, 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			edited(t, folder, func(m *evidence.Manifest) { m.Changes[0].File = "../outside" })
		},
		"a layer above the folder": func(t *testing.T, folder, outside string) {
			b, err := os.ReadFile(filepath.Join(folder, "layers", "000-memory"))
			if err == nil {
				err = os.WriteFile(outside, b, 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			edited(t, folder, func(m *evidence.Manifest) {
				for i := range m.Points {
					m.Points[i].Memory[0].Layers[0] = "../outside"
				}
				m.Files["../outside"] = m.Files["layers/000-memory"]
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := sealed(t)
			harm(t, d.Path, filepath.Join(filepath.Dir(d.Path), "outside"))
			seal := resealed(t, d.Path)
			if _, err := evidence.Open(d.Path); err == nil {
				t.Error("opened it")
			}
			if r := verify.Folder(d.Path, seal); r.Accepted() {
				t.Error("accepted it")
			}
		})
	}
}

// The verifier refuses a link, and does not look at what is behind it either.
func TestVerifyDoesNotLookOutside(t *testing.T) {
	d := sealed(t)
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("of another program"), 0o600); err != nil {
		t.Fatal(err)
	}
	layer := filepath.Join(d.Path, "layers", "000-memory")
	if err := errors.Join(os.Remove(layer), os.Symlink(outside, layer)); err != nil {
		t.Fatal(err)
	}
	r := verify.Folder(d.Path, resealed(t, d.Path))
	said := strings.Join(r.Problems, "\n")
	if !strings.Contains(said, "layers/000-memory is not a plain file") || strings.Contains(said, "whole layer") {
		t.Errorf("%s", said)
	}
}

// harms are changes to a manifest after which its points are not what FORMAT.md says points are.
var harms = map[string]func(*evidence.Manifest){
	"no points":              func(m *evidence.Manifest) { m.Points, m.Changes = nil, nil },
	"a point without memory": func(m *evidence.Manifest) { m.Points[1].Memory = []evidence.Region{} },
	"no memory anywhere": func(m *evidence.Manifest) {
		for i := range m.Points {
			m.Points[i].Memory = nil
		}
	},
	"one point, without memory": func(m *evidence.Manifest) {
		m.Points, m.Changes = m.Points[:1], nil
		m.Points[0].Memory = nil
	},
	"two points of one label": func(m *evidence.Manifest) { m.Points[2].Label = "P1" },
	"two points of one ID":    func(m *evidence.Manifest) { m.Points[2].ID = m.Points[1].ID },
	"a point without a label": func(m *evidence.Manifest) { m.Points[0].Label = "" },
	"a layer that is a state": func(m *evidence.Manifest) { m.Points[0].Disks[0].Layers[0] = "points/P0.state" },
	"a layer nobody listed":   func(m *evidence.Manifest) { m.Points[0].Memory[0].Layers[0] = "layers/none" },
	"memory without an end":   func(m *evidence.Manifest) { m.Points[0].Memory[0].Size = math.MaxUint64 },
	"memory nowhere":          func(m *evidence.Manifest) { m.Points[0].Memory[0].At = math.MaxUint64 - 4095 },
	// Neither of the first two has a page that is not all zeros, so everything else in the folder is as it should be.
	"an empty region": func(m *evidence.Manifest) {
		for i := range m.Points {
			m.Points[i].Memory = append(m.Points[i].Memory, evidence.Region{At: pages * 4096, Layers: []string{}, Content: hashOf(nil)})
		}
	},
	"a region inside another": func(m *evidence.Manifest) {
		for i := range m.Points {
			m.Points[i].Memory = append(m.Points[i].Memory, evidence.Region{At: 4096, Size: 4096, Layers: []string{}, Content: hashOf(nil)})
		}
	},
	"the same region twice": func(m *evidence.Manifest) {
		for i := range m.Points {
			m.Points[i].Memory = append(m.Points[i].Memory, m.Points[i].Memory[0])
		}
	},
	"regions that overlap by a page": func(m *evidence.Manifest) {
		for i := range m.Points {
			more := m.Points[i].Memory[0]
			more.At = (pages - 1) * 4096
			m.Points[i].Memory = append(m.Points[i].Memory, more)
		}
	},
	"a comparison too few": func(m *evidence.Manifest) { m.Changes = m.Changes[1:] },
}

func TestShape(t *testing.T) {
	for name, harm := range harms {
		t.Run(name, func(t *testing.T) {
			d := sealed(t)
			if r := verify.Folder(d.Path, edited(t, d.Path, harm)); r.Accepted() {
				t.Error("accepted it")
			}
			if name == "no points" || name == "a comparison too few" { // there is nothing in them to read wrong
				return
			}
			if _, err := evidence.Open(d.Path); err == nil {
				t.Error("opened it")
			}
		})
	}
}

// Regions that follow one another, or have a gap between them, are in order, whichever comes first.
func TestRegions(t *testing.T) {
	for _, at := range []uint64{pages * 4096, (pages + 10) * 4096} {
		for _, first := range []bool{false, true} {
			source, order := incident(t)
			for _, p := range source.(points).chains {
				more := p.Memory[0]
				if more.At = at; first {
					p.Memory = append([]chain.Region{more}, p.Memory...)
				} else {
					p.Memory = append(p.Memory, more)
				}
			}
			d, err := evidence.Seal(source, order)
			if err != nil {
				t.Fatal(err)
			}
			if accepted, err := both(t, d.Path, d.Seal); !accepted || err != nil {
				t.Errorf("one more at %d, the first in the list: %v: accepted %v, opened %v", at, first, accepted, err)
			}
		}
	}
}

// What could not be opened is not sealed in the first place.
func TestSealRefusesRegions(t *testing.T) {
	for _, more := range []chain.Region{{At: 0, Size: pages * 4096}, {At: 4096, Size: 4096}, {At: pages * 4096}} {
		source, order := incident(t)
		for _, p := range source.(points).chains {
			if more.Layers = p.Memory[0].Layers; more.Size < pages*4096 {
				more.Layers = nil
			}
			p.Memory = append(p.Memory, more)
		}
		if _, err := evidence.Seal(source, order); err == nil {
			t.Errorf("sealed %d bytes at %d twice", more.Size, more.At)
		}
	}
}

// FuzzManifest changes one thing in a manifest to anything at all. Whatever the verifier accepts can be opened, and
// whatever can be opened can be compared, or gives an error.
func FuzzManifest(f *testing.F) {
	source, order := incident(f)
	order.Say = func(string, ...any) {}
	d, err := evidence.Seal(source, order)
	if err != nil {
		f.Fatal(err)
	}
	whole, err := os.ReadFile(filepath.Join(d.Path, "manifest.json"))
	if err != nil {
		f.Fatal(err)
	}
	f.Add(byte(0), byte(1), "../outside", uint64(0))
	f.Add(byte(1), byte(0), "P1", uint64(0))
	f.Add(byte(5), byte(0), "", uint64(math.MaxUint64))
	f.Add(byte(20), byte(0), "", uint64(0))
	f.Fuzz(func(t *testing.T, what, where byte, text string, number uint64) {
		name := filepath.Join(d.Path, "manifest.json")
		if err := os.WriteFile(name, whole, 0o600); err != nil {
			t.Fatal(err)
		}
		seal := edited(t, d.Path, func(m *evidence.Manifest) {
			p := &m.Points[int(where)%len(m.Points)]
			switch what % 16 {
			case 0:
				p.State = text
			case 1:
				p.Label = text
			case 2:
				p.ID = text
			case 3:
				p.Memory = nil
			case 4:
				p.Memory[0].Size = number
			case 5:
				p.Memory[0].At = number
			case 6:
				p.Memory[0].Layers = append(p.Memory[0].Layers, text)
			case 7:
				p.Memory = append(p.Memory, p.Memory[0])
			case 8:
				p.Disks[0].Size = number
			case 9:
				p.Disks[0].Name = text
			case 10:
				p.Disks = p.Disks[:number%uint64(len(p.Disks)+1)]
			case 11:
				m.Files[text] = m.Files[p.State]
			case 12:
				m.Files[p.State] = nil
			case 13:
				m.Changes[0].File = text
			case 14:
				m.Points = m.Points[:number%4]
			case 15:
				p.Memory[0].Layers = p.Memory[0].Layers[:number%uint64(len(p.Memory[0].Layers)+1)]
			}
		})
		accepted := verify.Folder(d.Path, seal).Accepted()
		opened, err := evidence.Open(d.Path)
		if err != nil {
			if accepted {
				t.Errorf("accepted, and cannot be opened: %v", err)
			}
			return
		}
		for i := 1; i < len(opened.Manifest.Points); i++ {
			if c, err := scene.Compare(opened, opened.Manifest.Points[i-1].ID, opened.Manifest.Points[i].ID); err == nil {
				scene.Summarize(c, nil)
			} else if accepted {
				t.Errorf("accepted, and cannot be compared: %v", err)
			}
		}
	})
}
