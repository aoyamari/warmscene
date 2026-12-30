#!/bin/sh
# build.sh OUT: build the chain reader from virtax 0.1.24 in a new folder under the current one. Needs cargo and a C
# compiler. Paths of the machine it is built on do not end up in the program.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
out=$(realpath "$1")
work=$(mktemp -d "$PWD/chain-reader.XXXXXX")
curl -sSfL https://codeload.github.com/boxd-sh/virtax/tar.gz/refs/tags/v0.1.24 | tar -xz -C "$work" --strip-components=1
mkdir -p "$work/cluster/examples"
cp "$here/order.rs" "$work/cluster/examples/order.rs"
cd "$work"
rust=$(rustc --print sysroot)
export RUSTFLAGS="${RUSTFLAGS:-} --remap-path-prefix=$work=virtax --remap-path-prefix=${CARGO_HOME:-$HOME/.cargo}=cargo --remap-path-prefix=$rust=rust -C strip=symbols"
cargo build --release --locked -p virtax-cluster --example order
cp target/release/examples/order "$out"
echo "$work can be deleted"
