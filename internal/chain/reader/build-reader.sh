#!/bin/sh
# build-reader.sh [OUT]: builds chain-reader-0.1.24 again from its sources, and says whether it is the same, byte for
# byte, as the one in this folder. OUT keeps the new one.
#
# The source of virtax, Rust, and zig, whose C compiler does the linking, come from their makers, in the versions below
# and no others, and are checked against the hashes below. All of it stays in a new folder under the current one, which
# is deleted at the end. It needs Linux on x86-64 with curl, git and xz, 3 GB of disk, and no root.
set -eu

virtax=f7e1cdbd367136525934cd8ce0f84f4637a5a61b # the commit of the tag v0.1.24
rust=1.100.1
zig=0.13.0

here=$(cd "$(dirname "$0")" && pwd)
out=${1:+$(realpath "$1")}
work=$(mktemp -d "$PWD/build-reader.XXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 130' INT TERM
cd "$work"

# get URL SHA256 FOLDER N: unpacks a download into a folder, without the first N parts of the paths in it
get() {
	curl -sSfL -o download "$1"
	echo "$2  download" | sha256sum -c --quiet
	mkdir -p "$3"
	tar -xJf download -C "$3" --strip-components="$4"
	rm download
}

echo "Rust $rust and zig $zig"
rusts=https://static.rust-lang.org/dist
host=x86_64-unknown-linux-gnu
get $rusts/rustc-$rust-$host.tar.xz e8e8f0a79da23a7526aea34f2da59e96ea8f51e4ef5e5a3831f71f41e63a495e rust 2
get $rusts/rust-std-$rust-$host.tar.xz 27c6ff8ce7d6a968dc98c74e0c214a92a1e7b61d7c2b027189040bc649a4bdc1 rust 2
get $rusts/cargo-$rust-$host.tar.xz f0a81f7ea2e3238e85fadb3b9f5bc03111ed368697a04dd350567f6ed836d638 rust 2
# With the source of the standard library at hand, the compiler writes other paths into a program than without it.
get $rusts/rust-src-$rust.tar.xz 7fa2b6310c255785f6567c5745b38a7c75070703f777d0c8c53a867019b31128 rust 2
get https://ziglang.org/download/$zig/zig-linux-x86_64-$zig.tar.xz d45312e61ebcc48032b77bc4cf7fd6915c11fa16e4aad116b66c9468211230ea zig 1
mkdir bin tmp
printf '#!/bin/sh\nexec "%s/zig/zig" cc -target x86_64-linux-gnu.2.31 "$@"\n' "$work" > bin/cc
printf '#!/bin/sh\nexec "%s/zig/zig" ar "$@"\n' "$work" > bin/ar
chmod +x bin/cc bin/ar

echo "virtax $virtax"
git init -q virtax
git -C virtax fetch -q --depth 1 https://github.com/boxd-sh/virtax $virtax # git checks that it gets what the hash says
git -C virtax -c advice.detachedHead=false checkout -q FETCH_HEAD
mkdir -p virtax/cluster/examples
cp "$here/order.rs" virtax/cluster/examples/order.rs

# Nothing of the caller's settings gets in, and no path of this computer gets out.
cd virtax
env -i PATH="$work/bin:$work/rust/bin:/usr/bin:/bin" HOME="$work" TMPDIR="$work/tmp" CARGO_HOME="$work/cargo" CC="$work/bin/cc" \
	ZIG_GLOBAL_CACHE_DIR="$work/tmp/zig" ZIG_LOCAL_CACHE_DIR="$work/tmp/zig" \
	RUSTFLAGS="--remap-path-prefix=$work/virtax=virtax --remap-path-prefix=$work/cargo=cargo --remap-path-prefix=$work/rust=rust -C strip=symbols" \
	cargo build --quiet --release --locked -p virtax-cluster --example order
built=target/release/examples/order

[ -z "$out" ] || cp "$built" "$out"
sha256sum < "$built"
if cmp "$built" "$here/chain-reader-0.1.24"; then
	echo "the same, byte for byte, as chain-reader-0.1.24 here"
else
	echo "NOT the same as chain-reader-0.1.24 here"
	exit 1
fi
