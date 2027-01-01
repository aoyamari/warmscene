# What is in sealed evidence

`warmscene seal` writes one folder. Everything in it can be read with the description below and a few lines of any
language: no cluster, no pool, no Warmscene. `internal/verify` was written from this page alone and shares no code with
the program that writes the folder.

```
manifest.json            lists everything else
layers/000-memory        copies of the layers the points are made of, each once
layers/001-disk
points/P0.state          the processors and devices of a point, as virtax-vmm wrote them
changes/P0-P1.json       every page and block that changed from one point to the next
```

The **seal** is the SHA-256 of the bytes of `manifest.json`. The manifest has the size and the SHA-256 of every other
file, so the seal covers all of them.

All numbers in binary files are little-endian and have 8 bytes. A page, and a block of a disk, is 4096 bytes.

There is nothing in the folder but these folders and plain files: no link, no pipe, and no file the manifest does not
list. Every name in the manifest is a path from the folder itself, with `/`, and never leads out of it. No file has a
second name, in the folder or anywhere else (a hard link): it could be written to under that one. A reader checks all of
this before it looks at what the files hold, and stops if it is not so.

## manifest.json

| Field | What it is |
|---|---|
| `format` | `warmscene-evidence/1` |
| `virtax` | the release of virtax the points are of. A reader made for another one stops here. Evidence sealed before 2027 does not have it |
| `machine`, `why`, `sealed` | which machine, the note of whoever sealed it, and when, by the worker's clock |
| `points` | the points, oldest first |
| `points[].label` | `P0`, `P1` and so on |
| `points[].id`, `name`, `captured` | what the cluster calls the point, and when it says it was captured |
| `points[].state` | the file with its processors and devices |
| `points[].memory` | regions of the machine's memory: `at`, `size`, `layers`, `content` |
| `points[].disks` | its disks: `name`, `size`, `layers`, `content` |
| `changes` | one entry for each point and the one before it: `from`, `to`, `file`, and how many `pages` and `blocks` changed |
| `files` | by name: `size`, `sha256`, and for a layer `layer`, virtax's own name of it |

Labels and IDs are not empty, and no two points share one. Every point has at least one memory region, and no region is empty or
overlaps another of the same point. A `state` is one of the `files` in `points/`, each of the `layers` is one of those in
`layers/`, and the `file` of a comparison is one of those in `changes/`. A manifest that says anything else was not
written by `seal`, and is refused.

If the format of a point's `state` is known and says how much memory the machine had, the regions have all of it, from the
first byte on. `seal` checks that. `verify` does not read what is in a `state`.

`at` in a memory region, and every address of memory below, is a place in the memory *as virtax keeps it*: one byte
after another from 0 to the size of the memory. The guest sees the first 3 GiB at the same addresses and the rest from
4 GiB on.

## Layers

A memory region or a disk is put together from its `layers`, in the order given: each is laid over the ones before it.
What no layer wrote is zeros. A layer is one file:

1. The bytes the layer wrote.
2. A table of runs, 24 bytes each: where the run is in the region or on the disk; how long it is; and where its bytes
   are in this file, or 2⁶⁴−1 if the run is all zeros. Runs are in the order of their addresses, never overlap and are
   never empty. Runs of a disk may begin and end inside a block.
3. The last 24 bytes: how many runs there are; where the table starts; and the eight characters `WSLAYER1`.

Every byte before the table belongs to exactly one run. The bytes of the runs can be in another order than the runs: seen
in the order of where their bytes are, the runs that are not zeros begin at 0, follow each other with no gap and no
overlap, and end where the table starts. A reader has to check this. Lengths that add up do not show it.

## Content

`content` is one hash of all a region or a disk holds at that point: the SHA-256 of, for every page that is not all
zeros, in order, its number (its offset divided by 4096) and its SHA-256 (32 bytes).

## Changes

`changes/*.json` has `from` and `to` (IDs of points), `pages`, and `disks[].blocks`. Each entry has `at` and the SHA-256
of the page or block `before` and `after`, in the order of the regions and disks in the manifest and of the addresses in
them. These three can be found again from the layers, and `warmscene verify` does: the list must have every page and
block that differs, and no other.

A `file` with an empty `path` is one whose name the guest's kernel no longer had in memory, and whose disk did not have
the same file at that moment.

The rest of an entry (`now`, `mappings`, `file`, `wasOf` and so on) is what Warmscene read in the guest's own
structures: which process or file the page belonged to. The seal keeps it from being changed later. It does not make it
true: someone with root inside the machine can make its kernel say something false.

## What a seal is worth

- It shows that a folder is the one that was sealed, to someone who got the seal another way. It does not show when it
  was sealed or by whom. Send the seal to someone else, or into a ticket, at once.
- Root on the worker can change the pool before the points are sealed, and can seal something else altogether.
- It is of the bytes that were hashed. A folder that someone else can write to may be another one a moment later. So
  verify a copy that only you can write to, and use that same copy afterwards. Warmscene's own readers open every file
  once and hash again what they use, which ends in an error if the bytes are not the ones they checked.
- The folder has all of the machine's memory. Every password and key that was in it is in the folder, unencrypted.
