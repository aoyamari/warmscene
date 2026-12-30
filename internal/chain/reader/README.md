# The chain reader

`chain-reader-0.1.24` prints which layers a point is made of, lowest first, as the cluster's own record says. The record
is a store of virtax's, so the reader is built from virtax's source: `order.rs` becomes an example program of the crate
`virtax-cluster` at tag `v0.1.24`, and calls the replay code the worker itself uses. Virtax is not changed.
`./build.sh OUT` builds it.

Warmscene copies the record to memory, gives the copy to the reader, and deletes the copy. The record in use is never
opened by the reader.

## Licence

The reader links a part of virtax's core, so it is under virtax's licence for the core and not under Warmscene's:
PolyForm Noncommercial 1.0.0 with the Virtax Small Company Exception, both in `licenses/`. The licences of the other
crates in it are in `licenses/crates.txt`.

Required Notice: Copyright (c) 2026 Azin Tech Operating Company B.V.

The one here has sha256 `b9cff80f740db6994b7c0fde54333c63f3dc10a20c2261b9db5c1d34c1f74da7`.
