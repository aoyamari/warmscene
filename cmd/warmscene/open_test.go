package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aoyamari/warmscene/internal/vx"
)

// A stand-in for vx. Everything it makes gets an ID no one can guess, and it notes what it made, what it gave the ID of,
// and what it was asked to remove. In the cluster is a thing of each kind that somebody else made. What is named in
// FAILS works too, and its answer gets lost. LIST says what the list has then.
const standIn = `#!/bin/sh
cd "$THINGS" || exit 1
kind=$1 do=$2 what=$3
echo "$*" >>log
lost() { echo '{"failure":"timeout","message":"the answer got lost"}'; exit 1; }
case $do in
create|copy)
	while [ "$1" != --name ]; do shift; done
	n=$(($(cat n 2>/dev/null || echo 0) + 1)); echo $n >n
	id=$kind-$$-$n
	echo "$id" >>made
	echo "$2" >"name-$kind"
	[ "$kind" = "$FAILS" ] && { echo "$id" >lost; lost; }
	[ "$kind" = "$SILENT" ] && { echo '{}'; exit; }
	[ "$kind" = "$HANGS" ] && { echo "$id" >lost; exec sleep 60; }
	echo "$id" >>given
	echo "{\"id\":\"$id\"}" ;;
wait)
	[ "$kind wait" = "$FAILS" ] && lost
	echo '{}' ;;
list)
	[ "$LIST" = fails ] && lost
	name=$(cat "name-$kind")
	printf '{"%ss":[{"id":"%s-other","name":"other"}' "$kind" "$kind"
	[ "$LIST" = there ] || [ "$LIST" = twice ] && printf ',{"id":"%s","name":"%s"}' "$(cat lost)" "$name"
	[ "$LIST" = twice ] && printf ',{"id":"%s-namesake","name":"%s"}' "$kind" "$name"
	echo ']}' ;;
remove)
	echo "$what" >>removed
	[ "$what" = "$(cat stuck 2>/dev/null)" ] && lost
	echo '{}' ;;
get)
	echo "{\"id\":\"$what\"}" ;;
*)
	echo '{}' ;;
esac
`

// things runs the copying of a point with the stand-in and says what came of it.
type things struct{ folder string }

func cluster(t *testing.T, how map[string]string) *things {
	t.Helper()
	bin, folder := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "vx"), []byte(standIn), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("THINGS", folder)
	for _, name := range []string{"FAILS", "SILENT", "HANGS", "LIST"} {
		t.Setenv(name, how[name])
	}
	return &things{folder}
}

func (x *things) lines(name string) []string {
	b, _ := os.ReadFile(filepath.Join(x.folder, name))
	return strings.Fields(string(b))
}

func point() *vx.Point {
	p := &vx.Point{ID: "point"}
	for _, name := range []string{"boot", "data"} {
		p.Disks = append(p.Disks, struct {
			Name string `json:"name"`
			Disk string `json:"disk"`
		}{name, "disk-of-" + name})
	}
	return p
}

// Whatever goes wrong, what is removed is what the cluster said it had made for this, and nothing else. What may be left
// is told, and never found by its name and removed.
func TestRemovesOnlyItsOwn(t *testing.T) {
	const later, unread, listed = "it may appear later", "could not be read", "it is not removed"
	for _, c := range []struct {
		name string
		how  map[string]string
		want string // among what is said of the thing that got lost
		made int    // how many were made
	}{
		{"nothing goes wrong", nil, "", 4},
		{"the network's answer got lost, and it is not in the list yet", map[string]string{"FAILS": "network", "LIST": "late"}, later, 1},
		{"the network's answer got lost, and it is in the list", map[string]string{"FAILS": "network", "LIST": "there"}, listed, 1},
		{"the network's answer got lost, and there are two of the name", map[string]string{"FAILS": "network", "LIST": "twice"}, listed, 1},
		{"the network's answer got lost, and the list is not to be had", map[string]string{"FAILS": "network", "LIST": "fails"}, unread, 1},
		{"a disk's answer got lost, and it is not in the list yet", map[string]string{"FAILS": "disk", "LIST": "late"}, later, 2},
		{"a disk's answer got lost, and there are two of the name", map[string]string{"FAILS": "disk", "LIST": "twice"}, listed, 2},
		{"the machine's answer got lost, and it is not in the list yet", map[string]string{"FAILS": "machine", "LIST": "late"}, later, 4},
		{"the machine's answer got lost, and there are two of the name", map[string]string{"FAILS": "machine", "LIST": "twice"}, listed, 4},
		{"the machine's answer got lost, and the list is not to be had", map[string]string{"FAILS": "machine", "LIST": "fails"}, unread, 4},
		{"the answer about the machine has no ID", map[string]string{"SILENT": "machine", "LIST": "late"}, later, 4},
		{"the machine does not run", map[string]string{"FAILS": "machine wait"}, "", 4},
		{"a disk is never ready", map[string]string{"FAILS": "disk wait"}, "", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			x := cluster(t, c.how)
			made := &made{}
			m, err := made.copy(t.Context(), point())
			if (err == nil) != (len(c.how) == 0) || (m != nil) != (err == nil) {
				t.Fatalf("gave %v, %v", m, err)
			}
			if err != nil && !strings.Contains(err.Error(), c.want) {
				t.Errorf("said %v", err)
			}
			if err != nil && c.want == "" && strings.Contains(err.Error(), "may be left behind") {
				t.Errorf("said that something may be left, when it knows what it made: %v", err)
			}
			if c.want == listed {
				for _, id := range append(x.lines("lost"), map[bool][]string{true: {c.how["FAILS"] + "-namesake"}}[c.how["LIST"] == "twice"]...) {
					if !strings.Contains(err.Error(), "vx "+c.how["FAILS"]+" remove "+id) {
						t.Errorf("did not say how to remove %s: %v", id, err)
					}
				}
			}
			if err := made.remove(t.Context()); err != nil {
				t.Errorf("could not remove it: %v", err)
			}
			given := x.lines("given")
			slices.Reverse(given)
			if removed := x.lines("removed"); !slices.Equal(removed, given) || len(x.lines("made")) != c.made {
				t.Errorf("made %v, was told of %v, and removed %v", x.lines("made"), given, removed)
			}
		})
	}
}

// Stopped while the cluster is at work: the machine is made, and its ID never arrives.
func TestStoppedWhileMaking(t *testing.T) {
	x := cluster(t, map[string]string{"HANGS": "machine", "LIST": "late"})
	ctx, stop := context.WithCancel(t.Context())
	go func() {
		for len(x.lines("lost")) == 0 && ctx.Err() == nil {
			time.Sleep(10 * time.Millisecond)
		}
		stop()
	}()
	made := &made{}
	_, err := made.copy(ctx, point())
	if err == nil || !strings.Contains(err.Error(), "a machine named warmscene-open-") || !strings.Contains(err.Error(), "may be left behind") {
		t.Errorf("said %v", err)
	}
	if err := made.remove(t.Context()); err != nil {
		t.Error(err)
	}
	given := x.lines("given")
	slices.Reverse(given)
	if removed := x.lines("removed"); len(given) != 3 || !slices.Equal(removed, given) {
		t.Errorf("was told of %v and removed %v", given, removed)
	}
	// Stopped before anything was asked for, there is nothing to tell.
	x = cluster(t, nil)
	if _, err := made.copy(ctx, point()); err == nil || strings.Contains(err.Error(), "left behind") || len(x.lines("made")) > 0 {
		t.Errorf("stopped at once: %v, and made %v", err, x.lines("made"))
	}
}

// What could not be removed is told by its ID, and the rest is removed all the same.
func TestSaysWhatIsLeft(t *testing.T) {
	x := cluster(t, nil)
	made := &made{}
	if _, err := made.copy(t.Context(), point()); err != nil {
		t.Fatal(err)
	}
	stuck := x.lines("given")[1]
	if err := os.WriteFile(filepath.Join(x.folder, "stuck"), []byte(stuck+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := made.remove(t.Context())
	if err == nil || !strings.Contains(err.Error(), "disk "+stuck+" is left behind") || strings.Count(err.Error(), "is left behind") != 1 {
		t.Errorf("said %v", err)
	}
	if removed := x.lines("removed"); len(removed) != 4 {
		t.Errorf("tried to remove only %v", removed)
	}
}
