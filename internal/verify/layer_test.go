package verify_test

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/aoyamari/warmscene/internal/evidence"
	"github.com/aoyamari/warmscene/internal/scene"
	"github.com/aoyamari/warmscene/internal/verify"
)

// taken is a layer's file, taken apart as FORMAT.md says: the bytes, and for every run where it is, how long it is and
// where its bytes are.
type taken struct {
	bytes []byte
	runs  [][3]uint64
}

const ofZeros = ^uint64(0)

func apart(t *testing.T, path string) taken {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	table := binary.LittleEndian.Uint64(b[len(b)-16:])
	x := taken{bytes: b[:table]}
	for rows := b[table : len(b)-24]; len(rows) > 0; rows = rows[24:] {
		x.runs = append(x.runs, [3]uint64{binary.LittleEndian.Uint64(rows), binary.LittleEndian.Uint64(rows[8:]), binary.LittleEndian.Uint64(rows[16:])})
	}
	return x
}

func (x taken) write(t *testing.T, path string) {
	t.Helper()
	b := slices.Clone(x.bytes)
	for _, r := range x.runs {
		for _, n := range r {
			b = binary.LittleEndian.AppendUint64(b, n)
		}
	}
	b = binary.LittleEndian.AppendUint64(b, uint64(len(x.runs)))
	b = binary.LittleEndian.AppendUint64(b, uint64(len(x.bytes)))
	if err := os.WriteFile(path, append(b, "WSLAYER1"...), 0o600); err != nil {
		t.Fatal(err)
	}
}

// both gives what the two readers of a folder say of it: whether verify accepts it, and whether all its points can be
// opened and compared.
func both(t *testing.T, path, seal string) (accepted bool, opened error) {
	t.Helper()
	accepted = verify.Folder(path, seal).Accepted()
	d, err := evidence.Open(path)
	if err != nil {
		return accepted, err
	}
	for i := 1; i < len(d.Manifest.Points); i++ {
		if _, err := scene.Compare(d, d.Manifest.Points[i-1].ID, d.Manifest.Points[i].ID); err != nil {
			return accepted, err
		}
	}
	return accepted, nil
}

// Every byte of a layer is in exactly one run, for both readers. None of the changes here gives a point other content:
// a run that is moved is moved to bytes that are the same, and what is left over then belongs to nothing.
func TestEveryByteOnce(t *testing.T) {
	for name, c := range map[string]struct {
		do   func(t *testing.T, x *taken)
		good bool
	}{
		"as it was sealed": {func(*testing.T, *taken) {}, true},
		"the bytes in another order": {func(t *testing.T, x *taken) {
			var b []byte
			for i := len(x.runs) - 1; i >= 0; i-- {
				if r := &x.runs[i]; r[2] != ofZeros {
					part := x.bytes[r[2] : r[2]+r[1]]
					r[2], b = uint64(len(b)), append(b, part...)
				}
			}
			x.bytes = b
		}, true},
		"two runs of the same bytes": {func(t *testing.T, x *taken) {
			for i, a := range x.runs {
				for j, b := range x.runs[:i] {
					if a[2] != ofZeros && b[2] != ofZeros && a[1] == b[1] && string(x.bytes[a[2]:a[2]+a[1]]) == string(x.bytes[b[2]:b[2]+b[1]]) {
						x.runs[i][2] = x.runs[j][2]
						return
					}
				}
			}
			t.Fatal("no two runs are the same")
		}, false},
		"a run of nothing": {func(t *testing.T, x *taken) {
			last := x.runs[len(x.runs)-1]
			x.runs = append(x.runs, [3]uint64{last[0] + last[1], 0, 0})
		}, false},
		"a run of no zeros": {func(t *testing.T, x *taken) {
			last := x.runs[len(x.runs)-1]
			x.runs = append(x.runs, [3]uint64{last[0] + last[1], 0, ofZeros})
		}, false},
		"bytes in no run": {func(t *testing.T, x *taken) { x.bytes = append(x.bytes, make([]byte, 4096)...) }, false},
	} {
		for _, file := range []string{"layers/000-memory", "layers/001-disk"} {
			t.Run(name+" "+filepath.Base(file), func(t *testing.T) {
				d := sealed(t)
				path := filepath.Join(d.Path, file)
				x := apart(t, path)
				c.do(t, &x)
				x.write(t, path)
				accepted, err := both(t, d.Path, resealed(t, d.Path))
				if accepted != c.good {
					t.Errorf("verify accepted it: %v", accepted)
				}
				if (err == nil) != c.good {
					t.Errorf("opened and compared: %v", err)
				}
			})
		}
	}
}
