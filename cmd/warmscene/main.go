// Command warmscene looks at a virtax machine through the points captured of it during an incident.
package main

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/aoyamari/warmscene/internal/guest"
	"github.com/aoyamari/warmscene/internal/scene"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "warmscene:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("give a command: diff, maps")
	}
	switch args[0] {
	case "diff":
		return diff(args[1:])
	case "maps":
		return maps(args[1:])
	}
	return fmt.Errorf("no command %q", args[0])
}

func diff(args []string) error {
	set := flag.NewFlagSet("diff", flag.ExitOnError)
	quiet := set.String("quiet", "", "two points, A,B, between which nothing was done: what changed there is background")
	full := set.String("json", "", "write every change to this file")
	set.Parse(args)
	if set.NArg() != 2 {
		return fmt.Errorf("usage: warmscene diff [--quiet A,B] [--json FILE] A B")
	}
	var baseline scene.Quiet
	if *quiet != "" {
		a, b, _ := strings.Cut(*quiet, ",")
		d, err := scene.Compare(scene.Worker, a, b)
		if err != nil {
			return err
		}
		baseline = scene.QuietOf(d)
	}
	d, err := scene.Compare(scene.Worker, set.Arg(0), set.Arg(1))
	if err != nil {
		return err
	}
	s := scene.Summarize(d, baseline)
	if *full != "" {
		if err := write(*full, d, s); err != nil {
			return err
		}
	}
	print(d, s)
	return nil
}

func print(d *scene.Diff, s *scene.Summary) {
	fmt.Printf("%d pages of memory and %d blocks of disk changed\n", s.Pages, s.Blocks)
	for _, m := range []*scene.Moment{d.A, d.B} {
		if m.Kernel == nil {
			fmt.Printf("No page of memory has a name in point %s: %s\n", m.ID, m.KernelReason)
		}
		for _, x := range m.Disks {
			if x.FS == nil {
				fmt.Printf("No block of disk %s has a name in point %s: %s\n", x.Name, m.ID, x.Reason)
			}
		}
	}
	background := false
	for _, r := range s.Rows {
		if r.Background && !background {
			background = true
			fmt.Println("-- background --")
		}
		name := r.Name
		if r.Kind == "process" {
			name = fmt.Sprintf("%s/%d  %s", r.Name, r.PID, strings.Join(r.Command, " "))
		}
		fmt.Printf("%-8s %-8s %6d pages %6d blocks  %s", r.Kind, r.Status, r.Pages, r.Blocks, name)
		if r.OnlyMemory {
			fmt.Print("  [only in memory]")
		}
		if len(r.Holders) > 0 {
			fmt.Printf("  open in %s", strings.Join(r.Holders, ", "))
		}
		for _, x := range r.Sockets {
			fmt.Printf("\n%43s socket %s", "", x)
		}
		fmt.Println()
	}
	for _, x := range d.Stages {
		fmt.Printf("%s %.2fs  ", x.Name, x.Seconds)
	}
	fmt.Println()
}

type jsonPage struct {
	At            uint64        `json:"at"`
	Address       uint64        `json:"address"`
	Before, After string        `json:",omitempty"`
	Now           string        `json:"now"`
	Name          string        `json:"name,omitempty"`
	Mappings      []jsonMapping `json:"mappings,omitempty"`
	File          *guest.Cached `json:"file,omitempty"`
}

type jsonMapping struct {
	PID     int    `json:"pid"`
	Name    string `json:"name"`
	Address uint64 `json:"address"`
}

type jsonBlock struct {
	At    uint64      `json:"at"`
	After string      `json:"after"`
	Now   []jsonOwner `json:"now"`
}

type jsonOwner struct {
	Kind  string   `json:"kind"`
	Inode uint32   `json:"inode"`
	Paths []string `json:"paths,omitempty"`
	Block uint64   `json:"block"`
}

func write(path string, d *scene.Diff, s *scene.Summary) error {
	out := struct {
		A, B    string
		Stages  []scene.Stage
		Memory  any
		Kernels []string // which known kernel each point has
		Reasons []string // why it has none
		Pages   []jsonPage
		Disks   map[string]any
		Summary *scene.Summary
	}{A: d.A.ID, B: d.B.ID, Stages: d.Stages, Memory: d.Compared, Summary: s, Disks: map[string]any{}}
	for _, m := range []*scene.Moment{d.A, d.B} {
		build := ""
		if m.Kernel != nil {
			build = m.Kernel.Build
		}
		out.Kernels, out.Reasons = append(out.Kernels, build), append(out.Reasons, m.KernelReason)
	}
	for _, p := range d.Pages {
		x := jsonPage{At: p.At, Address: p.Address, Before: hex.EncodeToString(p.Before[:]), After: hex.EncodeToString(p.After[:]), Now: string(p.Now.Kind), Name: p.Now.Name, File: p.Now.File}
		for _, m := range p.Now.Mappings {
			x.Mappings = append(x.Mappings, jsonMapping{m.Process.PID, m.Process.Name, m.Address})
		}
		out.Pages = append(out.Pages, x)
	}
	for _, dd := range d.Disks {
		var blocks []jsonBlock
		for _, b := range dd.Blocks {
			x := jsonBlock{At: b.At, After: hex.EncodeToString(b.After[:])}
			for _, o := range b.Now {
				y := jsonOwner{Kind: o.Kind.String(), Block: o.Block}
				if o.Inode != nil {
					y.Inode, y.Paths = o.Inode.Number, o.Inode.Paths
				}
				x.Now = append(x.Now, y)
			}
			blocks = append(blocks, x)
		}
		out.Disks[dd.Name] = map[string]any{"mount": dd.Mount, "reason": dd.Reason, "compared": dd.Compared, "blocks": blocks}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewEncoder(f).Encode(out)
}

// maps lists every page of every process of a point, to hold against what the machine itself says.
func maps(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: warmscene maps POINT")
	}
	k, done, err := scene.Kernel(scene.Worker, args[0])
	if err != nil {
		return err
	}
	defer done()
	w := bufio.NewWriter(os.Stdout)
	defer w.Flush()
	k.EachMapping(func(p *guest.Process, address, page uint64) { fmt.Fprintf(w, "%d %x %x\n", p.PID, address/4096, page) })
	return k.Failed()
}
