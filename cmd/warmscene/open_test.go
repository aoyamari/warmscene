package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aoyamari/warmscene/internal/vx"
)

// A stand-in for vx that notes what it makes. Making the thing named in FAILS works too, and says that it did not.
const standIn = `#!/bin/sh
cd "$THINGS" || exit 1
kind=$1 do=$2
case $do in
create|copy)
	while [ "$1" != --name ]; do shift; done
	echo "$2" >"$kind"
	[ "$kind" = "$FAILS" ] && { echo '{"failure":"timeout","message":"the answer got lost"}'; exit 1; }
	echo "{\"id\":\"$kind-id\"}" ;;
list)
	printf '{"%ss":[{"id":"other","name":"other"}' "$kind"
	[ -e "$kind" ] && printf ',{"id":"%s-id","name":"%s"}' "$kind" "$(cat "$kind")"
	echo ']}' ;;
remove)
	[ "$3" = "$kind-id" ] && rm "$kind"
	echo '{}' ;;
*)
	echo '{}' ;;
esac
`

func TestNothingLeftBehind(t *testing.T) {
	for _, fails := range []string{"network", "disk", "machine"} {
		bin, things := t.TempDir(), t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "vx"), []byte(standIn), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
		t.Setenv("THINGS", things)
		t.Setenv("FAILS", fails)
		p := &vx.Point{ID: "point"}
		p.Disks = append(p.Disks, struct {
			Name string `json:"name"`
			Disk string `json:"disk"`
		}{"boot", "disk"})
		made := &made{}
		if _, err := made.copy(t.Context(), p); err == nil || !strings.Contains(err.Error(), "the answer got lost") {
			t.Errorf("%s: %v", fails, err)
		}
		if _, err := os.Stat(filepath.Join(things, fails)); err != nil {
			t.Errorf("%s was never made: %v", fails, err)
		}
		if err := made.remove(t.Context()); err != nil {
			t.Errorf("%s: %v", fails, err)
		}
		if left, err := os.ReadDir(things); err != nil || len(left) > 0 {
			t.Errorf("%s: %v is left, %v", fails, left, err)
		}
	}
}
