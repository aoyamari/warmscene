package main

import (
	"strings"
	"testing"
	"unicode"

	"github.com/aoyamari/warmscene/internal/scene"
)

// A program can call itself something that makes a terminal erase its line, or that looks like a line of its own.
func TestHostileNames(t *testing.T) {
	bad := "x\x1b[2K\x1b[1A\nprocess  running  \u202etxt.exe\xff"
	r := &scene.Row{Kind: "process", Name: bad, Status: "new", PID: 7, Command: []string{bad, "ok"}, Program: bad, Sockets: []string{"unix " + bad},
		Holders: []string{bad}, Before: map[string]int{bad: 1}, Left: &scene.Left{Had: 1, Taken: map[string]int{bad: 1}}}
	var out strings.Builder
	printRow(&out, r)
	if n := strings.Count(out.String(), "\n"); n != 8 {
		t.Errorf("%d lines and not 8:\n%q", n, out.String())
	}
	for _, c := range strings.ReplaceAll(out.String(), "\n", "") {
		if !unicode.IsPrint(c) || c == unicode.ReplacementChar {
			t.Errorf("%U reached the terminal", c)
		}
	}
	for _, name := range []string{"python3", "/srv/Größe 1.txt", "[kworker/u4:3]", ""} {
		if plain(name) != name {
			t.Errorf("%q became %q", name, plain(name))
		}
	}
}
