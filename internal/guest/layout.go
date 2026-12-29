package guest

import (
	"embed"
	"fmt"
	"strconv"
	"strings"
)

// Each file in kernels/ describes one build of the guest kernel: the exact line it prints about itself, the addresses
// of a few symbols, and the offsets of the fields a walk reads. kernels/README.md says how one is made.
//
//go:embed kernels/*.txt
var kernels embed.FS

type layout struct {
	name    string
	banner  string
	symbols map[string]uint64
	offsets map[string]uint64
}

func layouts() ([]*layout, error) {
	entries, err := kernels.ReadDir("kernels")
	if err != nil {
		return nil, err
	}
	var out []*layout
	for _, e := range entries {
		b, err := kernels.ReadFile("kernels/" + e.Name())
		if err != nil {
			return nil, err
		}
		l := &layout{name: strings.TrimSuffix(e.Name(), ".txt"), symbols: map[string]uint64{}, offsets: map[string]uint64{}}
		for i, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			kind, rest, _ := strings.Cut(line, " ")
			switch kind {
			case "banner":
				l.banner = rest
			case "symbol", "offset":
				key, text, _ := strings.Cut(rest, " ")
				value, err := strconv.ParseUint(text, 0, 64)
				if err != nil {
					return nil, fmt.Errorf("%s:%d: %w", e.Name(), i+1, err)
				}
				if kind == "symbol" {
					l.symbols[key] = value
				} else {
					l.offsets[key] = value
				}
			default:
				return nil, fmt.Errorf("%s:%d: %q", e.Name(), i+1, line)
			}
		}
		out = append(out, l)
	}
	return out, nil
}

// of gives an offset. A name that is not in the table is a mistake in this program, not in the guest.
func (l *layout) of(name string) uint64 {
	v, ok := l.offsets[name]
	if !ok {
		panic("no offset of " + name + " for " + l.name)
	}
	return v
}

func (l *layout) symbol(name string) uint64 {
	v, ok := l.symbols[name]
	if !ok {
		panic("no address of " + name + " for " + l.name)
	}
	return v
}
