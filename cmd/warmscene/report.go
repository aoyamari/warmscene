package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/aoyamari/warmscene/internal/evidence"
	"github.com/aoyamari/warmscene/internal/report"
	"github.com/aoyamari/warmscene/internal/scene"
)

func draw(args []string) error {
	set := flags("report", "[--quiet A,B] FOLDER FILE", `
Draws sealed evidence as one web page: a map of the machine's memory, moment after moment, with every page that changed
in its place and what it belonged to. FILE is a new file. It opens in any browser and loads nothing from anywhere.

The page has the names of programs and files in it, and none of what was in the memory.`)
	quiet := set.String("quiet", "", "two points, `A,B`, between which nothing special happened: what changed there is taken for background")
	parse(set, args, 2)
	d, err := evidence.Open(set.Arg(0))
	if err != nil {
		return err
	}
	defer d.Close()
	labels := map[string]string{}
	for _, p := range d.Manifest.Points {
		labels[p.ID] = p.Label
	}
	var baseline scene.Quiet
	var pair []string
	if *quiet != "" {
		a, b, two := strings.Cut(*quiet, ",")
		if !two {
			return fmt.Errorf("--quiet takes two points, A,B")
		}
		for _, p := range []*string{&a, &b} {
			if *p, err = d.Find(*p); err != nil {
				return err
			}
			pair = append(pair, labels[*p])
		}
		q, err := scene.Compare(d, a, b)
		if err != nil {
			return err
		}
		baseline = scene.QuietOf(q)
	}
	var steps []report.Step
	for i, p := range d.Manifest.Points[min(1, len(d.Manifest.Points)):] {
		x, err := scene.Compare(d, d.Manifest.Points[i].ID, p.ID)
		if err != nil {
			return err
		}
		steps = append(steps, report.Step{From: d.Manifest.Points[i].Label, To: p.Label, Diff: x, Summary: scene.Summarize(x, baseline)})
	}
	f, err := os.OpenFile(set.Arg(1), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := report.Write(shown(f), d.Manifest, d.Seal, pair, steps); err != nil {
		f.Close()
		os.Remove(set.Arg(1))
		return err
	}
	return f.Close()
}
