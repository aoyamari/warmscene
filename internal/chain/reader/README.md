# The chain reader

`chain-reader-0.1.24` prints which layers points are made of, lowest first, and where in the pool the segments of those
layers are, as the cluster's own record says. The record is a store of virtax's, so the reader is built from virtax's
source: `order.rs` becomes an example program of the crate `virtax-cluster` at tag `v0.1.24`, and calls the replay code
the worker itself uses. Virtax is not changed.

| | |
|---|---|
| sha256 of `chain-reader-0.1.24` | `92d2bead821b6e7f332a57410e811e466897bd1a928659ef7f33571bbce74f1e` |
| virtax | commit `f7e1cdbd367136525934cd8ce0f84f4637a5a61b`, which is tag `v0.1.24` |
| Rust | 1.100.1 (`20ddd01716a87c0fcf06ae4752d85a4abc15bcdf`), with `rust-src` |
| C compiler and linker | zig 0.13.0, for glibc 2.31 |

`./build-reader.sh` builds it again from these, checks every download, and compares the result with the program here byte
for byte. Two separate builds on another computer than the first gave the same bytes. Expect
other bytes with other versions, or without `rust-src`: its paths are in the program.

Warmscene copies the record to memory, gives the copy to the reader, and deletes the copy. The record in use is never
opened by the reader. What the reader said about a point is kept in `/run/warmscene`, which is in memory and only for
root: names of layers and places in the pool, and nothing of what they hold. It is used again only while the journal of
the record names neither the point nor its disks (`../kept.go`).

## Licence

The reader links a part of virtax's core, so it is under virtax's licence for the core and not under Warmscene's:
PolyForm Noncommercial 1.0.0 with the Virtax Small Company Exception, both in `licenses/`. The licences of the other
crates in it are in `licenses/crates.txt`, and of what the compiler adds in `licenses/toolchain.txt`.

Required Notice: Copyright (c) 2026 Azin Tech Operating Company B.V.
