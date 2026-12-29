# Kernels Warmscene knows

Warmscene reads a guest's processes out of the raw memory a point holds, so it has to know where the guest kernel keeps
them. Each `.txt` file here describes one build of a kernel. Virtax boots every machine that has no kernel of its own
with the same one, so one file covers all of them for a release of virtax.

A file holds:

- `banner`: the line the kernel prints about itself. Warmscene finds the kernel in the point's memory and compares this
  line byte for byte. If it differs, Warmscene names no processes at all and says why. It never tries a table that is
  merely close.
- `symbol`: where a symbol was linked. The kernel moves itself at boot; how far comes from the address of the system
  call entry in the point's processor state.
- `offset`: where a field is in a structure, or a constant.

## Adding a kernel

1. On a worker, take the banner, the symbols and the config from the kernel image virtax installed:

       python3 symbols.py /usr/share/virtax/guest/bzImage config

2. Unpack the same version of Linux from kernel.org and check its sha256. Put `config` in it as `.config` and
   `offsets.c` in `mm/`. Then, with a compiler of the same major version:

       make olddefconfig && make prepare && make mm/offsets.s
       grep -o '@@[^"]*' mm/offsets.s | sed 's/^@@/offset /'

   `make olddefconfig` must not change the config. If it does, the source is not the right one.

3. Put both outputs in a new file here. `go test ./internal/guest` checks its form. Then capture a machine and hold
   `warmscene maps POINT` against `/proc/PID/pagemap` in the machine.

`linux-6.18.66-virtax-0.1.24.txt` was made from the image with sha256
`083012a21897a720f8431fe8e37fca999cd57e200e3073668d339a76a21eae30`.
