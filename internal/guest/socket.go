package guest

import (
	"fmt"
	"net/netip"
	"strings"
)

var (
	families = map[uint16]string{1: "unix", 2: "ipv4", 10: "ipv6", 16: "netlink", 17: "packet", 40: "vsock"}
	kinds    = map[uint16]string{1: "stream", 2: "datagram", 3: "raw", 5: "seqpacket"}
	states   = map[byte]string{1: "established", 2: "syn sent", 3: "syn received", 4: "fin wait 1", 5: "fin wait 2", 6: "time wait", 7: "closed", 8: "close wait", 9: "last ack", 10: "listening", 11: "closing"}
)

func (k *Kernel) socket(inode uint64, descriptor int) Socket {
	out := Socket{Descriptor: descriptor}
	at := inode - k.layout.of("socket_alloc.vfs_inode")
	out.Type = kinds[k.u16(k.field(at, "socket.type"))]
	sock := k.pointer(at, "socket.sk")
	if sock == 0 {
		return out
	}
	family := k.u16(k.field(sock, "sock.__sk_common.skc_family"))
	if out.Family = families[family]; out.Family == "" {
		out.Family = fmt.Sprintf("family %d", family)
	}
	out.Unread = int(k.u32(k.field(sock, "sock.sk_receive_queue") + k.layout.of("sk_buff_head.qlen")))
	state := k.read(k.field(sock, "sock.__sk_common.skc_state"), 1)[0]
	switch family {
	case 2, 10:
		if out.Type == "stream" {
			out.State = states[state]
		}
		local, remote := k.read(k.field(sock, "sock.__sk_common.skc_rcv_saddr"), 4), k.read(k.field(sock, "sock.__sk_common.skc_daddr"), 4)
		if family == 10 {
			local, remote = k.read(k.field(sock, "sock.__sk_common.skc_v6_rcv_saddr"), 16), k.read(k.field(sock, "sock.__sk_common.skc_v6_daddr"), 16)
		}
		port := k.read(k.field(sock, "sock.__sk_common.skc_dport"), 2)
		out.Local = endpoint(local, k.u16(k.field(sock, "sock.__sk_common.skc_num")))
		if there := uint16(port[0])<<8 | uint16(port[1]); there != 0 {
			out.Remote = endpoint(remote, there)
		}
	case 1:
		out.State = states[state]
		out.Local = k.unix(sock)
		if peer := k.pointer(sock, "unix_sock.peer"); peer != 0 {
			out.Remote = k.unix(peer)
		}
	}
	return out
}

func endpoint(b []byte, port uint16) string {
	a, _ := netip.AddrFromSlice(b)
	return netip.AddrPortFrom(a.Unmap(), port).String()
}

func (k *Kernel) unix(sock uint64) string {
	at := k.pointer(sock, "unix_sock.addr")
	if at == 0 {
		return ""
	}
	size := k.u32(k.field(at, "unix_address.len"))
	if size <= 2 || size > 110 {
		return ""
	}
	name := string(k.read(k.field(at, "unix_address.name")+2, int(size-2)))
	if strings.HasPrefix(name, "\x00") {
		return "@" + strings.TrimRight(name[1:], "\x00")
	}
	name, _, _ = strings.Cut(name, "\x00")
	return name
}
