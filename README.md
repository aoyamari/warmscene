# Warmscene

**See what an incident changed inside a virtax machine, page by page, and step back into any moment of it.**

Something is wrong with a machine that has to keep running. Rebooting it destroys the evidence, and logging in changes
it. Warmscene captures a few points of the machine while it runs, reads them straight out of virtax's pool, and answers
the questions an investigator asks first:

- **What changed between two moments?** Every 4 KiB page of memory and every block of disk whose bytes differ, each
  named by the process or the file it belongs to. New programs, new sockets, files that exist only in memory.
- **What did a program leave behind?** For each process that ended: how many of its pages still lie in free memory with
  every byte as it was, how many were overwritten, and who has the rest now.
- **What was it like at that moment?** Run the machine again from any of the points: same processes, same memory, same
  open sockets, alone in a network with no way out. The real machine never notices.
- **Can I prove it later?** One folder, one hash. Anyone can check it on any computer, with no cluster and no virtax.

Nothing is installed in the machine, nothing runs in it, and nothing is booted to compare two points.

Warmscene is an investigation tool. It is **not a backup**: see [Neighbours](#neighbours).

## Try it

You need a worker with **virtax 0.1.24**, root on it, and a machine that boots virtax's own guest kernel from an ext4
disk. That is what virtax gives any image you run. [Limits](#limits) says why it is that strict.

```sh
CGO_ENABLED=0 go build -trimpath -o warmscene ./cmd/warmscene     # Go 1.27, no other dependency

sudo -E ./warmscene seal --points 3 --every 30s web evidence      # capture three moments, keep the evidence
sudo ./warmscene diff --in evidence P0 P1                         # what changed from the first to the second
sudo -E ./warmscene open --in evidence P1                         # a shell in the machine as it was then
./warmscene verify evidence SEAL                                  # on any computer; SEAL is what seal printed
```

`seal` and `open` talk to the cluster through `vx`. Points you already have work too: `warmscene diff POINT POINT`.

With `--quiet A,B`, two points between which nothing special happened, `diff` moves what always changes in this machine
below a line marked *background*. It never leaves anything out: every page and block that changed is counted in exactly
one row.

## How it works

A virtax point is a chain of layers. Each capture freezes the pages and blocks written since the one before it, so two
points of one machine share all their lower layers, and only the layers between them can hold a difference. Warmscene
reads just those.

| Step | Where the answer comes from |
|---|---|
| Which layers, in which order, where in the pool | The worker's copy of the cluster's record, replayed by virtax's own code on a copy in memory. Never guessed from names: virtax joins layers of memory |
| The bytes | The pool file, read only, each segment header and each checksum checked |
| Which pages differ | Both sides of every page a newer layer wrote, compared byte for byte |
| Whose page it is | The guest kernel's own structures in the point's raw memory: its task list, page tables, page descriptors, page cache and sockets |
| Whose block it is | The ext4 filesystem on the point's disk, with its journal applied in memory |

What Warmscene does not know, it does not name. A kernel that does not print, byte for byte, the line of a known build
gets no process names at all, and the reason is printed. A damaged segment or a broken chain is an error, never a
shorter answer.

What the record says about a point is remembered in `/run/warmscene`, so that the next comparison does not read the
whole record again. It is used only while the record's journal has named neither that point nor its disks since.

The sealed folder is described in [FORMAT.md](FORMAT.md). The checker in `internal/verify` was written from that page
and shares no code with the program that writes the folder; a test keeps it so.

## What was measured

On 29 and 30 December 2026, on one worker with virtax 0.1.24: a cloud server whose disk has a burst allowance. What
counts as a pass was written down before each test. The workloads were our own, and small: a handful of processes.

**Time to compare two points** of a machine with 512 MiB of memory and 8,000 to 10,000 changed pages, with nothing of
the pool or the record cached in memory. The disk decides, so here are both. Each cell is six measurements in two runs
of commit `932b9b6`, and the speed of the disk was checked before each one:

| | Rested disk (84 to 165 MiB/s) | Burst allowance used up (12 MiB/s) |
|---|---|---|
| The first comparison of two points | 4.7 to 5.6 s | **20.3 to 20.9 s** |
| Any later one of the same points | 2.2 to 2.7 s | 13.6 to 14.5 s |
| The version of 29 December, on the same points | 9.1 to 9.6 s | 22.7 to 23.6 s |

All of them gave the same pages with the same hashes.

**Time to seal** three points, captured 30 seconds apart, in four runs, three of them with an earlier build. The disk
was not checked before these. The copy ran at 61 to 84 MiB/s, and takes longer on a slower disk.

| | 512 MiB | 2 GiB |
|---|---|---|
| From the command to the hash, 60 s of it waiting | 75 to 77 s | 93 to 94 s |
| The machine stands still at the first capture | 189 to 228 ms | 409 to 445 ms |
| and at each later one | 59 to 93 ms | 68 to 95 ms |
| Size of the evidence | 0.6 GiB | 1.4 GiB |

**Whether the names are right**, against sources that share no code with Warmscene. The fifth row is of seven runs on a
machine of 512 MiB. The others are of one full run on machines of 512 MiB to 4 GiB, one of them grown while it ran:

| What was checked | Against | Checked | Wrong |
|---|---|---|---|
| The process and the address of a page | marks the test wrote | 1,632 pages | 0 |
| The file and the block of a page | marks the test wrote | 12,888 pages | 0 |
| The use of every changed block of disk | `debugfs` | 13,201 blocks | 0 |
| Every page of four processes on each machine | the guest's `/proc/PID/pagemap` | 658,014 pages | 0 |
| What became of the memory of programs that ended | the guest's `/proc/kpageflags` | 191,356 of 195,988 pages | 0 |
| A sealed folder with one byte changed | must be refused | 70 folders | 0 |

For the 4,632 pages left out of the fifth row there was nothing to check against: the guest's answer changed between the
two times it was asked, or its kernel does not say what such a page is for, as with free pages a processor keeps for
itself. In one of the seven runs that was more than a tenth of one program's pages, so by the rule set before, that run
did not pass.

## Limits

**It is tied to one version.** Warmscene reads structures virtax makes no promise about.

- **virtax 0.1.24 only.** No other version was tried, and the cluster's record may look different in the next one.
- **The guest kernel virtax 0.1.24 ships (Linux 6.18.66), on x86-64.** With any other kernel the changed pages are still
  found and hashed, but no page gets a name. [`internal/guest/kernels`](internal/guest/kernels) says how to add one.
- **ext4 only.** On another filesystem the changed blocks are found and hashed, without file names.
- One worker, whose pool is one file. Several workers, and other kinds of storage, were never tried.

**What the evidence proves, and what it does not.**

- The seal proves that the folder has not changed since it was sealed. It does not prove when, or by whom. Send the hash
  somewhere else at once: **root on the worker can rewrite both the evidence and its record**, or change the pool before
  anything is sealed.
- The names come from the guest's kernel. Root inside the machine can lie to it. `verify` checks the bytes and the list
  of changes; it cannot check that a process told the truth about its name.
- Processes that began and ended between two points leave only pages nobody has any more. They are counted, not named.
- virtax's pool keeps checksums of memory, but none of the data of a disk. If the pool file was damaged there before
  the sealing, Warmscene cannot notice.
- If the machine is busy while a point is captured, a small share of pages is caught in between: the page and the
  kernel's note about it are of different instants. With the workload held still at the capture there were none.

**Secrets.**

- **The evidence holds all of the machine's memory, and with it every secret that was in there,** in the clear. The
  folder is `0700` and its files are `0600`. The rest is up to you.
- virtax keeps its pool file, and the files it makes for pins, readable by every user of the worker (mode `0644`).
  Warmscene makes no pins and cannot change that.
- **Deleting a point does not wipe it.** Its memory can be read in the pool until something else is written there.

**Time depends on the disk.** One goal set before the first test, that a comparison of a 512 MiB machine never takes
more than 15 seconds, was **missed** on 29 December (19.9 s), and that result stands. The table shows why: the same
program on the same two points takes 9 or 23 seconds, depending on the disk. Warmscene reads less since then, but on a
disk whose burst allowance is used up, the first comparison of two points still takes 20 seconds.

It can be much worse. With seven workloads in the machine, on a worker that had itself run short of processor and disk,
a comparison took up to 141 seconds. In a rehearsal on a slow disk, sealing a machine of 2 GiB took 250.

## Neighbours

Other entries come close, and some do more than Warmscene in their own direction:

- [Lifeboat](https://github.com/Milliebanned/lifeboat) backs up every machine of a cluster at one moment, encrypted, and
  restores them on another server. It can also read a machine's memory or disk at an earlier moment. If you want your
  machines back after a disaster, use Lifeboat. It does not say what changed between two moments, or whose it was.
- [underglass](https://github.com/caelum0x/underglass) reads the processes, files and sockets of a machine that is
  running now, from the host, with no agent. It does not compare points, look at blocks of disk, or seal anything.
- [kiln](https://github.com/kabirrajsingh/kiln) has a `diff` of two points too: it boots a clone of each and compares
  the files of a workspace, with a recorder inside the machine. So comparing two points is not new. Naming every changed
  page and block without booting either point is.
- [receipt-drill](https://github.com/dc-infosec/receipt-drill) proves one business incident with cold boots of the
  points' disks, and has an offline verifier for its report.
- [mitosis](https://github.com/zalana28/mitosis) treats points as versions of an application, to branch, merge and
  bisect. It compares what the application says, not pages and blocks.

## What is new here

All of it was written for the virtax holiday hackathon, from 29 December 2026 on: the reader of the pool, of ext4 and of
the guest's kernel, the evidence format, and the checker. Nothing in virtax is patched, replaced or restarted. One part
is virtax's own: the program that replays the cluster's record is built from virtax's source, with a small `main` of
ours (`internal/chain/reader`).

## Licence

Two licences, and a program built from this repository falls under both:

- **Warmscene's own code is under the MIT licence.**
- **`internal/chain/reader` links a part of the virtax core, which is under the PolyForm Noncommercial License 1.0.0**
  with the Virtax Small Company Exception. So is that folder. Commercial use needs what that licence asks for, whatever
  the MIT part allows.

Required Notice: Copyright (c) 2026 Azin Tech Operating Company B.V.

The texts are in [LICENSE](LICENSE) and [`internal/chain/reader/licenses`](internal/chain/reader/licenses), with the
licences of all other code in that program.

## Tests

`go test ./...` needs no cluster and no root. The measurements above were made on a real cluster, against the guest's
own `/proc`, `debugfs`, and a second reader of the pool that shares no code with this one.
