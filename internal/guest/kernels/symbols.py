#!/usr/bin/env python3
"""symbols.py BZIMAGE [CONFIG]: print the banner and symbol lines of a kernel's file here, and write its config to CONFIG.

The kernel is taken as it is on the worker. Its symbols come out of its own kallsyms tables, which every kernel with
CONFIG_KALLSYMS carries; no System.map is needed."""
import struct, sys, zlib

WANT = "_text _end entry_SYSCALL_64 linux_banner vmemmap_base init_task".split()


def unpacked(image):
    at = image.find(b"\x1f\x8b\x08")
    while at >= 0:
        try:
            return zlib.decompressobj(31).decompress(image[at:])
        except zlib.error:
            at = image.find(b"\x1f\x8b\x08", at + 1)
    sys.exit("no gzip kernel in this image")


v = unpacked(open(sys.argv[1], "rb").read())
u32 = lambda at: struct.unpack_from("<I", v, at)[0]
up = lambda at, n: (at + n - 1) & -n


def tokens():
    "the 256 tokens names are made of, checked against the index that follows them"
    at = v.find(b"".join(b"%d\0" % k for k in range(10)))
    while at >= 0:
        start = at
        for back in range(60):
            table, p = [], start
            for _ in range(256):
                end = v.index(0, p)
                table.append(v[p:end])
                p = end + 1
            index = up(p, 8)
            places = struct.unpack_from("<256H", v, index)
            if places[0] == 0 and all(b == a + len(t) + 1 for a, b, t in zip(places, places[1:], table)):
                return start, table, index + 512
            start = v.rindex(0, 0, start - 1) + 1
        at = v.find(b"".join(b"%d\0" % k for k in range(10)), at + 1)
    sys.exit("no kallsyms tokens")


def step(at):
    "one packed name: where its tokens are and where the next name starts"
    n, at = v[at], at + 1
    if n & 128:
        n, at = n & 127 | v[at] << 7, at + 1
    return at, at + n


def names(table_at, table):
    "every symbol's name, found by its markers: one for each 256 names, right before the tokens"
    end = table_at
    while u32(end - 4) == 0:
        end -= 4
    markers = end - 4
    while u32(markers - 4) < u32(markers):
        markers -= 4
    groups = (end - markers) // 4
    for count in range((groups - 1) * 256 + 1, groups * 256 + 1):
        at = v.rfind(struct.pack("<I", count), 0, markers)
        while at > 0:
            first = p = up(at + 4, 8)
            if at % 4 == 0 and p < markers:
                for i in range(min(768, count)):
                    if i % 256 == 0 and u32(markers + i // 64) != p - first:
                        break
                    p = step(p)[1]
                else:
                    out, p = [], first
                    for _ in range(count):
                        a, p = step(p)
                        out.append(b"".join(table[c] for c in v[a:p])[1:].decode("latin1"))
                    return out
            at = v.rfind(struct.pack("<I", count), max(0, markers - 12_000_000), at)
    sys.exit("no kallsyms names")


table_at, table, after = tokens()
found = names(table_at, table)
offsets = struct.unpack_from("<%dI" % len(found), v, after)
if any(a > b for a, b in zip(offsets, offsets[1:])):
    sys.exit("the symbols' offsets are not where this script expects them")
base = struct.unpack_from("<Q", v, up(after + 4 * len(found), 8))[0]
where = dict(zip(found, offsets))
at = v.find(b"Linux version ")
print("banner", v[at : v.index(b"\n", at)].decode())
for name in WANT:
    print("symbol", name, hex(base + where[name]))
if len(sys.argv) > 2:
    at = v.find(b"IKCFG_ST")
    if at < 0:
        sys.exit("this kernel does not carry its config")
    open(sys.argv[2], "wb").write(zlib.decompressobj(31).decompress(v[at + 8 :]))
