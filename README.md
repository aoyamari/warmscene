# Warmscene

Demo video (2:45): https://youtu.be/Sis-vat6yDU

**See what an incident changed inside a virtax machine, page by page, and step back into any moment of it.**

## Requirements

**virtax 0.1.24, and no other release. Newer ones are not supported yet.** Warmscene reads files that virtax keeps for
itself, and they change from one release to the next. virtax's installer takes the newest release unless the cluster file
names one, so name it, as below. Besides that you need:

- an x86-64 server with that cluster on it, root on its worker, and a pool that is one file;
- a machine that boots virtax's own guest kernel from an ext4 disk, which is what virtax gives any image you run;
- Go 1.27, to build Warmscene.

### Install virtax 0.1.24

It takes a new cluster: once a newer release has raised the rules of a cluster, no older one can run it. On your own
computer:

```sh
curl -fsSL https://storage.googleapis.com/virtax-releases/install-virtax-install.sh | VIRTAX_VERSION=0.1.24 sh
./virtax-install init --example single-node     # writes cluster.toml, for you to fill in
```

In `cluster.toml`, change `version` from `"latest"`, so that this part reads:

```toml
[release]
url = "https://storage.googleapis.com/virtax-releases"
version = "0.1.24"
```

Then `./virtax-install up cluster.toml`, and on the worker, the `vx` of the same release:

```sh
curl -fsSL https://storage.googleapis.com/virtax-releases/install-vx.sh | VIRTAX_VERSION=0.1.24 sh
```

For the next commands, and for Warmscene, `$HOME/.local/bin`, where that puts `vx`, has to be on the worker's `PATH`, and
there `VIRTAX_API` has to be the server's address and `VIRTAX_API_KEY` the key in `.virtax-state/api-key`, which
`virtax-install` left next to `cluster.toml`:

```sh
vx version             # vx 0.1.24, built from f7e1cdbd367136525934cd8ce0f84f4637a5a61b.
vx cluster version     # The cluster runs build 725b80e7220e75ca. It applies changes by rules 12.
```

With another release, `seal` and `open` say so and stop before they touch the machine: no point is captured, and nothing
is made.

## What it does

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

![A map of 512 MiB of memory. A program that calls itself a kernel thread has ended, and nearly all of its pages still lie there with every byte as it was.](docs/left.png)

*The memory of a small web shop, one dot a page, some twenty seconds after an intruder took every trace away and left.
What is red was the intruder's, and is still there.*

Warmscene is an investigation tool. It is **not a backup**: see [Neighbours](#neighbours).

## Try it

On a worker with [virtax 0.1.24](#install-virtax-0124), and only there. [Limits](#limits) says why it is that strict.

```sh
git clone https://github.com/aoyamari/warmscene && cd warmscene
CGO_ENABLED=0 go build -trimpath -o warmscene ./cmd/warmscene     # Go 1.27, no other dependency

# root, but with your vx and your cluster: sudo alone keeps neither
asroot() { sudo --preserve-env=VIRTAX_API,VIRTAX_API_KEY env "PATH=$PATH" "$@"; }

vx machine list                                                   # MACHINE below is an ID from here: mch_…
asroot ./warmscene seal --points 3 --every 30s MACHINE evidence   # capture three moments, keep the evidence
asroot ./warmscene diff --in evidence P0 P1                       # what changed from the first to the second
asroot ./warmscene open --in evidence P1                          # a shell in the machine as it was then
asroot ./warmscene report evidence report.html                    # a map of it all, for any browser, offline
asroot ./warmscene verify evidence SEAL                           # SEAL is what seal printed; needs no root elsewhere
```

`seal` and `open` talk to the cluster through `vx`, which reads the cluster's address from `VIRTAX_API` and a key from
`VIRTAX_API_KEY`. Points you already have work too, by their IDs: `warmscene diff POINT POINT`. The points `seal` captured
stay in the cluster until you remove them: `vx point remove POINT`. The evidence and the drawing belong to root. To look
at the drawing on another computer, take a copy: `sudo cat report.html > copy.html`.

If the folder has been out of your hands, **copy it to a place that only you can write to, run `verify` on that copy, and
use that same copy from then on**. An `ACCEPTED` is about the folder as it was at that moment, and says nothing about one
that somebody else can still change. `diff --in`, `open --in` and `report` check that the files are the ones the manifest
lists, and refuse a folder that leads anywhere outside itself. Only `verify` is told the seal, so only `verify` can say
that the manifest is the one that was sealed.

All of them open each file once and hash what they read of it a second time when they use it. If someone writes to the
folder while a command runs, the command uses the bytes it checked or ends with an error. A folder with a file too many,
a link, or a hard link in it is refused by all of them, so make the copy with `cp -r` and not with one that links files.

With `--quiet A,B`, two points between which nothing special happened, `diff` moves what always changes in this machine
below a line marked *background*. It never leaves anything out: every page and block that changed is counted in exactly
one row. `report` takes `--quiet` too.

With `--hide-ids`, any command shortens the cluster's IDs in what it prints or draws (`mch_…`). It hides those and nothing
else: addresses, paths, and the names and arguments of programs stay, and so does whatever a command prints in a machine
that `open` runs. The evidence keeps the IDs too.

## An incident, from start to end

This one is staged, and you can stage it yourself, in about four minutes:

```sh
CGO_ENABLED=0 go build -trimpath -o demo/check ./demo             # says, before anything is made, if this can work here
asroot python3 demo/rehearse.py FOLDER
asroot python3 demo/rehearse.py --remove                          # removes whatever has a name beginning with warmscene-demo
```

It builds its machine from a public image and three Debian packages, so the worker needs the internet for it. A small
shop takes orders in a machine of 512 MiB. Two points of it were captured as a matter of routine. Then someone comes in
through a hole in the shop, and payouts go to another account. The shop's owner runs one command, and between the two
moments it captures, the intruder cleans up and leaves:

```sh
asroot ./warmscene seal --with POINT,POINT --points 2 --why "Customers see a strange payout account" MACHINE evidence
```

**Whoever logs in now sees nothing wrong.** No process, no port, no stolen file, no line in the log, and the right
account. All that is left on the disk are a few more compiled modules in Python's own cache.

**What came**, by `diff --in evidence --quiet P0,P1 P1 P2`. Eleven lines about Python's own files are left out here:

```
9872 pages of memory and 1290 blocks of disk changed
process  new        5192 pages      0 blocks  kworker/u4:3/4270  [kworker/u4:3]
                                            runs /usr/local/bin/python3.13
                                            socket ipv4 stream 127.0.0.1:4444, listening
file     new         318 pages      0 blocks  /dev/shm/.X2 (deleted)  [only in memory]  open in kworker/u4:3/4270
file     new          97 pages     97 blocks  /srv/shop/static/.thumbs.tar.gz
file     changed       1 pages      1 blocks  /srv/shop/config.json
file     changed       0 pages      1 blocks  /srv/shop/static/
-- background --
process  running     455 pages      0 blocks  python3/2  python3 /app/shop.py
...
```

In `ps` it passes for a thread of the kernel. It is a Python program, it listens on the loopback, it has a file open
that no listing of files shows, and it has put something next to the shop's pictures.

**What was left when it had gone**, by `diff --in evidence --quiet P0,P1 P2 P3`:

```
process  ended         0 pages      0 blocks  kworker/u4:3/4270  [kworker/u4:3]
                                            had 5197 pages of its own, 20.3 MiB
                                              4968 are in no use and still hold its bytes
                                               229 are in no use and were overwritten
file     removed       0 pages      0 blocks  /srv/shop/static/.thumbs.tar.gz
file     changed      60 pages     52 blocks  /srv/shop/access.log
file     changed       1 pages      0 blocks  /srv/shop/config.json
...
```

**And back to the moment when it was there**: `open --in evidence P2` runs the machine from that point, in a network
with no way out. The program answers on its loopback port, with a session key that was never anywhere but in its memory:

```
$ ss -lntp
LISTEN 0      0          127.0.0.1:4444      0.0.0.0:*    users:(("kworker/u4:3",pid=4270,fd=4))
$ python3 -c "import socket; s = socket.create_connection(('127.0.0.1', 4444)); ..."
{"session": "b4ed…", "customers": 20000, "payouts": "acct_7731_west"}
```

![The same map while the intruder was there, and the list of what it changed.](docs/came.png)

Meanwhile the shop went on selling. [What was measured](#what-was-measured) says how much it noticed.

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
gets no process names at all, and the reason is printed. A damaged segment, a broken chain, a processor state that is cut
short, or a point that does not hold all of its machine's memory is an error, never a shorter answer, and `seal` does not
seal such a point.

What the record says about a point is remembered in `/run/warmscene`, so that the next comparison does not read the
whole record again. It is used only while the record's journal has named neither that point nor its disks since.

The sealed folder is described in [FORMAT.md](FORMAT.md). The checker in `internal/verify` was written from that page
and shares no code with the program that writes the folder; a test keeps it so.

The drawing is one file that loads nothing: there is no URL in it, and a policy that lets a browser fetch nothing else.
Its names come from a
machine an intruder may have had, so they are only ever text, there and in the terminal. A program that hides terminal
codes in its name, to erase its own line, gets that name printed in quotes with the codes spelled out.

## What was measured

On 29 and 30 December 2026, on one worker with virtax 0.1.24: a cloud server whose disk has a burst allowance. What
counts as a pass was written down before each test. The workloads were our own, and small: a handful of processes.

**Time to compare two points** of a machine with 512 MiB of memory and about 8,000 to 10,000 changed pages, with nothing
of the pool or the record cached in memory. The disk decides, so here are both. Each cell is six measurements in two
runs of commit `932b9b6`, and the speed of the disk was checked before each one:

| | Rested disk (84 to 165 MiB/s) | Burst allowance used up (12 MiB/s) |
|---|---|---|
| The first comparison of two points | 4.7 to 5.6 s | **20.3 to 20.9 s** |
| Any later one of the same points | 2.2 to 2.7 s | 13.6 to 14.5 s |
| The version of 29 December, on the same points | 9.1 to 9.6 s | 22.7 to 23.6 s |

In these runs, all of them gave the same pages with the same hashes. That is a result of the runs in this table, not a
guarantee that two versions of Warmscene always give the same output.

**Time to seal** three points, captured 30 seconds apart, in four runs, three of them with an earlier build. The disk
was not checked before these. Copying the layers takes longer on a slower one.

| | 512 MiB | 2 GiB |
|---|---|---|
| From the command to the hash, 60 s of it waiting | 75 to 77 s | 93 to 94 s |
| The machine stands still at the first capture | 189 to 228 ms | 409 to 445 ms |
| and at each later one | 59 to 93 ms | 68 to 95 ms |
| Size of the evidence | 0.6 GiB | 1.4 GiB |

**The staged incident**, two runs on 30 December. The intruder told the test its number, its session key and the hash of
every page of the list it stole. Warmscene was told nothing. What it had to find was written down before the runs, and
it found all of it in both. The disk read 80 to 154 MiB/s around the comparisons.

| | Run 1 | Run 2 |
|---|---|---|
| Two routine points and two new ones, 30 s apart, sealed after | 42.0 s | 42.3 s |
| Orders placed during the run, and failed | 7,942, none | 7,905, none |
| The longest an order waited at the two captures, against 3 ms as a rule | 147 and 149 ms | 137 and 140 ms |
| Pages of the stolen list still in memory after the intruder had left | 316 of 316 | 316 of 316 |
| Lines above the background when it came, and when it left | 16 and 7 | 18 and 7 |

**Whether the names are right**, against sources that share no code with Warmscene. The fifth row is of seven runs on a
machine of 512 MiB. The others are of one full run on machines of 512 MiB to 4 GiB, one of them grown while it ran. The
counts, machine by machine and run by run, are in [docs/counts.json](docs/counts.json):

| What was checked | Against | Checked | Wrong |
|---|---|---|---|
| The process and the address of a page | marks the test wrote | 1,632 pages | 0 |
| The file and the block of a page | marks the test wrote | 12,888 pages | 0 |
| The file a changed block of disk belongs to, or that it has none | `debugfs` | 13,201 blocks | 0 |
| Every mapping recorded for the selected processes, four on each machine | the guest's `/proc/PID/pagemap` | 658,014 pages | 0 |
| What became of the memory of programs that ended | the guest's `/proc/kpageflags` | 191,356 of 195,988 pages | 0 |
| A sealed folder with one byte changed | must be refused | 70 folders | 0 |

For the 4,632 pages left out of the fifth row there was nothing to check against: the guest's answer changed between the
two times it was asked, or its kernel does not say what such a page is for, as with free pages a processor keeps for
itself. In one of the seven runs that was more than a tenth of one program's pages, so by the rule set before, that run
**failed**.

**The zeros are of what is in this table, and of nothing else.** The marked pages and blocks were made by the test, and
the pages of processes are of the few it asked about. What Warmscene calls the kernel's own, its objects, stacks, page
tables, disk buffers and free pages, was never held against another source.

## Limits

**It is tied to one version.** Warmscene reads structures virtax makes no promise about.

- **virtax 0.1.24 only.** Newer releases keep the cluster's record by newer rules, 16 in virtax 0.1.29, and the reader in
  here knows rules 5 to 12. Before they touch a machine, `seal` and `open` ask the cluster for its rules and its build, and `vx`
  for its release; `seal`, `diff` and `maps` look at what virtax's installer noted on the worker. `seal` also reads the
  whole record once before the first capture, which takes as long as the disk needs for it. `verify`, and `diff`, `open`
  and `report` on evidence, go by the release that the evidence says it is of.
- **The guest kernel virtax 0.1.24 ships (Linux 6.18.66), on x86-64.** virtax 0.1.29 ships another build of it. `seal`
  refuses a worker with another one, and a machine that boots a kernel of its own (`efi`). It cannot see every case: a
  machine that has been running since before the worker was upgraded still has the older kernel. Then the changed pages are
  found and hashed, but no page gets a name. [`internal/guest/kernels`](internal/guest/kernels) says how to add one.
- **ext4 only.** On another filesystem the changed blocks are found and hashed, without file names.
- One worker, whose pool is one file. Several workers, and other kinds of storage, were never tried.

**What the evidence proves, and what it does not.**

- The seal proves that the folder has not changed since it was sealed. It does not prove when, or by whom. Send the hash
  somewhere else at once: **root on the worker can rewrite both the evidence and its record**, or change the pool before
  anything is sealed.
- The names come from the guest's kernel. Root inside the machine can lie to it. `verify` checks the bytes and the list
  of changes; it cannot check that a process told the truth about its name.
- A file is called `new` only if the older point shows that it was not there. Where nobody can tell, because the kernel
  of one of the two points is not known or the older filesystem could not be read, it is `changed`. One case is left: a
  file made in the last seconds before the older point, not on its disk yet, and with none of its pages among the changed
  ones, is still called new.
- Processes that began and ended between two points leave only pages nobody has any more. They are counted, not named.
- `--quiet` compares amounts, not meaning. A file that is made anew is always above the line, and so is a program with a
  connection it did not have before, be it only a customer's. And an intruder who does little, inside a program that is
  always busy, may stay below it.
- virtax's pool keeps checksums of memory, but none of the data of a disk. If the pool file was damaged there before
  the sealing, Warmscene cannot notice.
- If the machine is busy while a point is captured, a small share of pages is caught in between: the page and the
  kernel's note about it are of different instants. With the workload held still at the capture there were none.

**Some of our own tests could have passed with nothing to test.** They were not run again, so this is what is known:

- That the guest's kernel was recognised, and that blocks agree with `debugfs`: these two checks would pass on an empty
  list. The results that were kept name 24 kernels, and have twelve counts of blocks, none of them zero.
- That a diff of the evidence is the diff of the pool: this check did ask that pages had changed, and they had: 10,071,
  1,340, 10,528 and 1,747 of them. It did not ask the same of blocks. So by itself it does not show that the two lists
  of blocks, which were the same, had anything in them.
- That whoever logs in after the intruder left sees nothing of it: this would pass if the commands had printed nothing at
  all. The two outputs that were kept have the processes and the sockets of the machine in them.
- The same diff once more after the cluster's points were gone: no count was kept. It was held against the change lists
  inside the evidence, which had been counted just before.
- That the faster ways of comparing in the table of times gave the same names as the one before: this would pass if none
  gave any. What was kept is one fingerprint of the pages and their names together, so it does not show that there were
  names.
- That the drawing has no URL in it: the check of the staged incident looked at the page only up to its data, and not at
  the script after it. A unit test looks at all of the page.

**What it does with files that were made to mislead it.** It refuses evidence with links or hard links in it, files the
manifest does not list, names that lead out of the folder, and sizes that cannot be, and there are tests for each. It
sets no limit to the time it takes: whoever has root in a machine can build page tables that take very long to walk, and
more memory than the worker has. Between two points it looks at 2²⁷ written pages (512 GiB) of each region and each disk
at most, and refuses more. A page that several layers wrote counts once for each, so a long chain can be refused too,
and there is no limit for all of them together. A damaged map in the pool can have it set aside a little more memory
than the map has room for, before it is refused.

**What it does not check.** The journal of the cluster's record, a file of the fjall database, has checksums.
Warmscene does not look at them when it decides whether a remembered answer is still good, so with a damaged journal it
could use one that is out of date. And an `ACCEPTED` does not say that `diff` can read the folder: `verify` does not ask
that the layers of a point begin with those of the point before, or that its memory is as large as its processor state
says. `diff` and `report` do, and refuse a folder without.

**What stays behind when it is cut off.** Stopped with Ctrl-C, `seal` and `open` try to undo what they began. That is an
attempt and no guarantee. `open` removes only what the cluster gave it the ID of. If an answer got lost, or the removing
fails, it says what may be left and how to remove it, and leaves that to you: anyone can give a thing the same name.
Killed outright, `seal` leaves a folder named `FOLDER.partial`, a copy of the record can stay in `/dev/shm`, and `open`
leaves its copy of the machine, with disks and a network that all have names beginning with `warmscene-open-`. A file
that `--json` or `report` could not write to its end, on a full disk, can stay there too.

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
the guest's kernel, the evidence format, the checker, and the drawing. Nothing in virtax is patched, replaced or
restarted. One part is virtax's own: the program that replays the cluster's record is built from virtax's source, with a
small `main` of ours (`internal/chain/reader`).

## The one binary in this repository

`internal/chain/reader/chain-reader-0.1.24` replays the cluster's record, and is here so that building Warmscene takes
nothing but Go. There is no other compiled program in the repository.

| | |
|---|---|
| sha256 | `92d2bead821b6e7f332a57410e811e466897bd1a928659ef7f33571bbce74f1e` |
| Source | [`order.rs`](internal/chain/reader/order.rs) and virtax at commit `f7e1cdbd367136525934cd8ce0f84f4637a5a61b`, tag `v0.1.24` |
| Compiler | Rust 1.100.1, linked by zig 0.13.0 |
| To build it again | `internal/chain/reader/build-reader.sh`, about six minutes on four cores, no root |

It can be built again byte for byte: two separate builds, each with downloads of its own and on another computer than
the first, gave this same hash, and you can compare it for yourself, because the script ends by doing just that.

## Licence

Two licences for the code, and a program built from this repository falls under both. [LICENSE](LICENSE) says which
applies where:

- **Warmscene's own code is under the MIT licence.**
- **`internal/chain/reader` links a part of the virtax core, which is under the PolyForm Noncommercial License 1.0.0**
  with the Virtax Small Company Exception. So is that folder, which has
  [a LICENSE of its own](internal/chain/reader/LICENSE). Commercial use needs what that licence asks for, whatever the MIT
  part allows.

Required Notice: Copyright (c) 2026 Azin Tech Operating Company B.V.

The drawing carries the typeface B612, made for the displays of cockpits, under the
[SIL Open Font License](internal/report/fonts/OFL.txt).

The texts are in [LICENSE](LICENSE) and [`internal/chain/reader/licenses`](internal/chain/reader/licenses), with the
licences of all other code in that program.

## Tests

`go test ./...` needs no cluster and no root. What tests the rehearsal needs `python3`, and is skipped without it. The measurements above were made on a real cluster, against the guest's
own `/proc`, `debugfs`, and a second reader of the pool that shares no code with this one.
