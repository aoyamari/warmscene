package verify_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aoyamari/warmscene/internal/chain"
	"github.com/aoyamari/warmscene/internal/evidence"
	"github.com/aoyamari/warmscene/internal/guesttest"
	"github.com/aoyamari/warmscene/internal/pool"
	"github.com/aoyamari/warmscene/internal/scene"
)

// stated is a worker whose points all have the same processor state.
type stated struct {
	points
	state []byte
}

type statedPool struct {
	*pool.Pool
	state []byte
}

func (p statedPool) State(string) ([]byte, error) { return p.state, nil }

func (s stated) Points(ids []string, timer *scene.Timer) (map[string]*chain.Point, scene.Store, error) {
	chains, store, err := s.points.Points(ids, timer)
	if err != nil {
		return nil, nil, err
	}
	return chains, statedPool{store.(*pool.Pool), s.state}, nil
}

// A point is sealed if its memory is all there and every byte of it is in one place, and otherwise it is not, whether
// it is sealed alone or with others. What is sealed can be opened and verified.
func TestSealsWholePointsOnly(t *testing.T) {
	const all = pages * 4096
	type regions = []chain.Region
	other := []byte("a state of no known kind")
	state := func(memory uint64) []byte { return guesttest.State(memory, true) }
	for name, c := range map[string]struct {
		regions func(layers []string) regions
		state   []byte
		refused string
	}{
		"whole":                            {func(l []string) regions { return regions{{Size: all, Layers: l}} }, state(all), ""},
		"whole, in a state nobody knows":   {func(l []string) regions { return regions{{Size: all, Layers: l}} }, other, ""},
		"whole, and no kernel runs":        {func(l []string) regions { return regions{{Size: all, Layers: l}} }, guesttest.State(all, false), ""},
		"whole, in two parts":              {func(l []string) regions { return regions{{Size: all, Layers: l}, {At: all, Size: all, Layers: l}} }, state(2 * all), ""},
		"whole, the second part first":     {func(l []string) regions { return regions{{At: all, Size: all, Layers: l}, {Size: all, Layers: l}} }, state(2 * all), ""},
		"the same twice":                   {func(l []string) regions { return regions{{Size: all, Layers: l}, {Size: all, Layers: l}} }, other, "overlap at 0"},
		"the same twice, in a known state": {func(l []string) regions { return regions{{Size: all, Layers: l}, {Size: all, Layers: l}} }, state(all), "overlap at 0"},
		"two parts that share a page": {func(l []string) regions {
			return regions{{Size: all, Layers: l}, {At: all - 4096, Size: all, Layers: l}}
		}, other, "overlap at 3682304"},
		"two that share it, the second first": {func(l []string) regions {
			return regions{{At: all - 4096, Size: all, Layers: l}, {Size: all, Layers: l}}
		}, other, "overlap at 3682304"},
		"one inside another, with no layers": {func(l []string) regions { return regions{{Size: all, Layers: l}, {At: 4096, Size: 4096}} }, other, "overlap at 4096"},
		"an empty part after the rest":       {func(l []string) regions { return regions{{Size: all, Layers: l}, {At: all}} }, other, "a memory region at 3686400 has 0 bytes"},
		"an empty part before the rest":      {func(l []string) regions { return regions{{}, {Size: all, Layers: l}} }, other, "a memory region at 0 has 0 bytes"},
		"an empty part, in a known state":    {func(l []string) regions { return regions{{Size: all, Layers: l}, {At: all}} }, state(all), "a memory region at 3686400 has 0 bytes"},
		"a part where no memory can be":      {func(l []string) regions { return regions{{Size: all, Layers: l}, {At: 1 << 61, Size: all, Layers: l}} }, other, "bytes at 2305843009213693952"},
		"a page too few":                     {func(l []string) regions { return regions{{Size: all, Layers: l}} }, state(all + 4096), "does not hold all of its machine's memory"},
		"a page too few, and no kernel runs": {func(l []string) regions { return regions{{Size: all, Layers: l}} }, guesttest.State(all+4096, false), "does not hold all of its machine's memory"},
		"a gap": {func(l []string) regions {
			return regions{{Size: all, Layers: l}, {At: all + 4096, Size: all, Layers: l}}
		}, state(2 * all), "does not hold all of its machine's memory"},
		"whole, in a state that is not all there": {func(l []string) regions { return regions{{Size: all, Layers: l}} }, state(all)[:40], "its processor state is cut short"},
	} {
		for _, number := range []string{"A", "ABC"} {
			t.Run(name+", "+number, func(t *testing.T) {
				from, order := incident(t)
				source := stated{from.(points), c.state}
				for id, p := range source.chains {
					if !strings.Contains(number, id) {
						delete(source.chains, id)
						delete(order.Points, id)
						continue
					}
					p.Memory = c.regions(p.Memory[0].Layers)
				}
				d, err := evidence.Seal(source, order)
				if c.refused != "" {
					if err == nil || !strings.Contains(err.Error(), c.refused) {
						t.Errorf("sealed it: %v", err)
					}
					if left, err := os.ReadDir(filepath.Dir(order.Folder)); err != nil || len(left) > 0 {
						t.Errorf("%v is left, %v", left, err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				defer d.Close()
				if accepted, err := both(t, d.Path, d.Seal); !accepted || err != nil || len(d.Manifest.Points) != len(number) {
					t.Errorf("%d points: accepted %v, opened %v", len(d.Manifest.Points), accepted, err)
				}
			})
		}
	}
}
