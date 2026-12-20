//go:build !linux

package diag

import (
	"errors"
	"net"
)

func setDontFragment(net.PacketConn, bool) error {
	return errors.New("don't fragment is only supported on Linux")
}
