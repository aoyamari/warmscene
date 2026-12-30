package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/aoyamari/warmscene/internal/scene"
)

func diff(args []string) error {
	set := flags("diff", "[--in FOLDER] [--quiet A,B] [--json FILE] A B", `
Says what changed in a machine between point A and the later point B: every 4 KiB page of memory and block of disk
whose bytes differ, by the process or the file it belongs to.`)
	folder := set.String("in", "", "read the points from sealed evidence in this `folder`; they are called P0, P1 and so on there")
	quiet := set.String("quiet", "", "two points, `A,B`, between which nothing special happened: what changed there is taken for background")
	full := set.String("json", "", "also write every change to this `file`")
	parse(set, args, 2)
	a, b := set.Arg(0), set.Arg(1)
	q, r, two := strings.Cut(*quiet, ",")
	names := []*string{&a, &b}
	if *quiet != "" {
		if !two {
			return fmt.Errorf("--quiet takes two points, A,B")
		}
		names = append(names, &q, &r)
	}
	source, err := from(*folder, names...)
	if err != nil {
		return err
	}
	var baseline scene.Quiet
	if *quiet != "" {
		d, err := scene.Compare(source, q, r)
		if err != nil {
			return err
		}
		baseline = scene.QuietOf(d)
	}
	d, err := scene.Compare(source, a, b)
	if err != nil {
		return err
	}
	s := scene.Summarize(d, baseline)
	if *full != "" {
		c := scene.Record(d)
		c.Stages, c.Work, c.Summary = d.Stages, &d.Compared, s
		if err := write(*full, c); err != nil {
			return err
		}
	}
	print(d, s)
	return nil
}

func write(path string, c *scene.Changes) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(shown(f)).Encode(c); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func print(d *scene.Diff, s *scene.Summary) {
	fmt.Fprintf(stdout, "%d pages of memory and %d blocks of disk changed\n", s.Pages, s.Blocks)
	for _, m := range []*scene.Moment{d.A, d.B} {
		if m.Kernel == nil {
			fmt.Fprintf(stdout, "No page of memory has a name in point %s: %s\n", m.ID, m.KernelReason)
		}
		for _, x := range m.Disks {
			if x.FS == nil {
				fmt.Fprintf(stdout, "No block of disk %s has a name in point %s: %s\n", x.Name, m.ID, x.Reason)
			}
		}
	}
	background := false
	for _, r := range s.Rows {
		if r.Background && !background {
			background = true
			fmt.Fprintln(stdout, "-- background --")
		}
		printRow(stdout, r)
	}
}

// printRow prints one row, and what else is known about it on lines of its own below.
func printRow(w io.Writer, r *scene.Row) {
	name := plain(r.Name)
	if r.Kind == "process" {
		name = fmt.Sprintf("%s/%d  %s", name, r.PID, plain(strings.Join(r.Command, " ")))
	}
	fmt.Fprintf(w, "%-8s %-8s %6d pages %6d blocks  %s", r.Kind, r.Status, r.Pages, r.Blocks, name)
	if r.OnlyMemory {
		fmt.Fprint(w, "  [only in memory]")
	}
	if len(r.Holders) > 0 {
		fmt.Fprintf(w, "  open in %s", plain(strings.Join(r.Holders, ", ")))
	}
	below := func(format string, a ...any) { fmt.Fprintf(w, "\n%43s "+format, append([]any{""}, a...)...) }
	if r.Status == "new" && r.Program != "" {
		below("runs %s", plain(r.Program))
	}
	for _, who := range slices.Sorted(maps.Keys(r.Before)) {
		below("%d pages were %s before", r.Before[who], plain(who))
	}
	if l := r.Left; l != nil && l.Had > 0 {
		below("had %d pages of its own, %.1f MiB", l.Had, float64(l.Had)/256)
		below("%6d are in no use and still hold its bytes", len(l.Whole))
		below("%6d are in no use and were overwritten", len(l.Overwritten))
		for _, who := range slices.Sorted(maps.Keys(l.Taken)) {
			below("%6d belong to %s now", l.Taken[who], plain(who))
		}
	}
	for _, x := range r.Sockets {
		below("socket %s", plain(x))
	}
	fmt.Fprintln(w)
}
