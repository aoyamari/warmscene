package main

import (
	"io"
	"os"
	"regexp"
)

// All a command prints goes through these two, and all it writes for others to read through shown.
var stdout, stderr io.Writer = os.Stdout, os.Stderr

var hiding bool

// hideIDs is what --hide-ids does: from here on, the cluster's IDs of machines, points, disks and networks are cut down
// to what kind of thing they name.
func hideIDs(string) error {
	hiding = true
	stdout, stderr = hider{os.Stdout}, hider{os.Stderr}
	return nil
}

func shown(w io.Writer) io.Writer {
	if hiding {
		return hider{w}
	}
	return w
}

var anID = regexp.MustCompile(`([a-z]{3})_[0-9a-f]{16,}`)

// hider writes a text without the IDs in it. An ID has to come in one piece, as it does from everything that prints here.
type hider struct{ to io.Writer }

func (h hider) Write(b []byte) (int, error) {
	if _, err := h.to.Write(anID.ReplaceAll(b, []byte("${1}_…"))); err != nil {
		return 0, err
	}
	return len(b), nil
}
