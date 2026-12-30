package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestHiddenIDs(t *testing.T) {
	var out strings.Builder
	w := hider{&out}
	id := "0123456789abcdef0123"
	for _, x := range [][2]string{
		{"captured pnt_" + id + "\n", "captured pnt_…\n"},
		{`{"machine":"mch_` + id + ` web","points":[{"id":"pnt_` + id + `"},{"id":"pnt_` + id + `"}]}`, `{"machine":"mch_… web","points":[{"id":"pnt_…"},{"id":"pnt_…"}]}`},
		{"--with pnt_" + id + ",pnt_" + id + " mch_" + id, "--with pnt_…,pnt_… mch_…"},
		{"seal " + id + id + " in my_folder, dsk_1", "seal " + id + id + " in my_folder, dsk_1"},
	} {
		out.Reset()
		if n, err := fmt.Fprint(w, x[0]); n != len(x[0]) || err != nil || out.String() != x[1] {
			t.Errorf("%q became %q (%d, %v)", x[0], out.String(), n, err)
		}
	}
}
