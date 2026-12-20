package diag

import (
	"net"
	"syscall"
)

// ipv6DontFrag is IPV6_DONTFRAG, which package syscall does not name.
const ipv6DontFrag = 62

// setDontFragment sets Don't Fragment on IPv4 packets (path MTU discovery
// "do": oversized sends fail with EMSGSIZE, routers answer "fragmentation
// needed") and disables local fragmentation of IPv6 ones.
func setDontFragment(c net.PacketConn, v6 bool) error {
	sc, ok := c.(syscall.Conn)
	if !ok {
		return syscall.EINVAL
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return err
	}
	var serr error
	err = raw.Control(func(fd uintptr) {
		if v6 {
			serr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IPV6, ipv6DontFrag, 1)
		} else {
			serr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_MTU_DISCOVER, syscall.IP_PMTUDISC_DO)
		}
	})
	if err != nil {
		return err
	}
	return serr
}
