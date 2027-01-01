// Command warmscene looks at a virtax machine through the points captured of it during an incident.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/aoyamari/warmscene/internal/chain"
	"github.com/aoyamari/warmscene/internal/evidence"
	"github.com/aoyamari/warmscene/internal/guest"
	"github.com/aoyamari/warmscene/internal/scene"
	"github.com/aoyamari/warmscene/internal/support"
	"github.com/aoyamari/warmscene/internal/verify"
)

const usage = `warmscene shows what an incident changed in a virtax machine, and lets you stand in any moment of it.

  warmscene seal MACHINE FOLDER     capture a few points and seal them as evidence
  warmscene diff A B                what changed between two points: which processes, which files
  warmscene open POINT [-- COMMAND] run the machine again from a point, alone, with no way out
  warmscene verify FOLDER SEAL      check evidence, on any computer
  warmscene report FOLDER FILE      draw evidence as one web page: a map of the memory, moment after moment
  warmscene maps POINT              list every page of every process

Each command says more with --help. seal, maps, and diff without --in read the worker's own files, so they run as root
on the worker. seal and open use vx.
`

func main() {
	ctx, stop := context.WithCancel(context.Background())
	scene.ThisWorker.Context = ctx
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-signals
		stop()
		// seal and open undo what they began. The others only read, but for a copy of the cluster's record.
		if len(os.Args) > 1 && os.Args[1] != "seal" && os.Args[1] != "open" {
			chain.Settle()
			os.Exit(130)
		}
	}()
	err := run(ctx, os.Args[1:])
	var ended *exec.ExitError
	switch {
	case err != nil && ctx.Err() != nil: // stopped by a signal
		if !errors.Is(err, context.Canceled) && !errors.As(err, &ended) {
			fmt.Fprintln(stderr, "warmscene:", err)
		}
		os.Exit(130)
	case errors.As(err, &ended): // the command in an opened machine ended with a code of its own
		os.Exit(max(ended.ExitCode(), 1))
	case errors.Is(err, errRejected):
		os.Exit(1)
	case err != nil:
		fmt.Fprintln(stderr, "warmscene:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	switch args[0] {
	case "seal":
		return seal(ctx, args[1:])
	case "diff":
		return diff(args[1:])
	case "open":
		return open(ctx, args[1:])
	case "verify":
		return check(args[1:])
	case "report":
		return draw(args[1:])
	case "maps":
		return listMaps(args[1:])
	case "help", "--help", "-h":
		fmt.Print(usage)
		return nil
	}
	return fmt.Errorf("there is no command %q: warmscene help lists them", args[0])
}

// flags makes the flags of one command, with the one that all of them have.
func flags(name, line, more string) *flag.FlagSet {
	set := flag.NewFlagSet(name, flag.ExitOnError)
	set.Usage = func() {
		fmt.Fprintf(set.Output(), "usage: warmscene %s %s\n\n%s\n", name, line, strings.TrimSpace(more))
		fmt.Fprintln(set.Output())
		set.PrintDefaults()
	}
	set.BoolFunc("hide-ids", "shorten the cluster's IDs in what is printed or drawn, to show it to others", hideIDs)
	return set
}

func parse(set *flag.FlagSet, args []string, n int) {
	set.Parse(args)
	if set.NArg() != n {
		set.Usage()
		os.Exit(2)
	}
}

// plain gives a name that came out of a machine in a form that is safe to print. A program can call itself anything, also
// the codes that make a terminal erase the line above, so a name that has more than printable characters is quoted.
func plain(name string) string {
	for _, c := range name {
		if c == utf8.RuneError || !strconv.IsPrint(c) {
			return strconv.Quote(name)
		}
	}
	return name
}

// from gives the source of points: the worker, or sealed evidence if a folder was named. Points of evidence go by
// their labels too.
func from(folder string, points ...*string) (scene.Source, error) {
	if folder == "" {
		return scene.ThisWorker, support.Worker(scene.ThisWorker.Installed)
	}
	d, err := evidence.Open(folder)
	if err != nil {
		return nil, err
	}
	for _, p := range points {
		if *p, err = d.Find(*p); err != nil {
			return nil, err
		}
	}
	return d, nil
}

var errRejected = errors.New("rejected")

func check(args []string) error {
	set := flags("verify", "FOLDER SEAL", `
Checks that a folder is the evidence that was sealed: the manifest is the one the seal is of, every file is as it was,
the layers give the content each point had, and comparing the points gives the same changes again. SEAL is what
"warmscene seal" printed. Keep it away from the folder: whoever can write both can replace both.`)
	parse(set, args, 2)
	r := verify.Folder(set.Arg(0), set.Arg(1))
	if r.Virtax != "" && len(r.Problems) == 0 {
		return support.Evidence(r.Virtax)
	}
	if !r.Accepted() {
		fmt.Fprintln(stdout, "REJECTED")
		for _, p := range r.Problems {
			fmt.Fprintln(stdout, " ", plain(p))
		}
		return errRejected
	}
	fmt.Fprintf(stdout, "ACCEPTED: %d points in %d files, %.0f MiB\n", r.Points, r.Files, float64(r.Bytes)/(1<<20))
	fmt.Fprintf(stdout, "  found again: %d changed pages of memory and %d changed blocks of disk\n", r.Pages, r.Blocks)
	return nil
}

func listMaps(args []string) error {
	set := flags("maps", "[--in FOLDER] [--names] POINT", `
Lists every page of every process of a point, to hold against /proc/PID/pagemap in the machine: the process, the page
of its address space, and the page of physical memory, in hexadecimal.`)
	folder := set.String("in", "", "read the point from sealed evidence in this `folder`")
	names := set.Bool("names", false, "add the name of the process: two may have the same number, if one is in a container")
	parse(set, args, 1)
	point := set.Arg(0)
	source, err := from(*folder, &point)
	if err != nil {
		return err
	}
	return printMaps(source, point, *names)
}

// printMaps lists all pages, or nothing at all if any part of the point could not be read. Once the kernel is there, the
// pages are too: listing them reads nothing any more.
func printMaps(source scene.Source, point string, names bool) error {
	k, store, err := scene.Kernel(source, point)
	if err != nil {
		return err
	}
	defer store.Close()
	if err := k.Failed(); err != nil {
		return err
	}
	w := bufio.NewWriter(stdout)
	k.EachMapping(func(p *guest.Process, address, page uint64) {
		fmt.Fprintf(w, "%d %x %x", p.PID, address/4096, page)
		if names {
			fmt.Fprintf(w, " %s", plain(p.Name))
		}
		fmt.Fprintln(w)
	})
	return w.Flush()
}
