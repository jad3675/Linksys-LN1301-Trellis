package diag

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"syscall"
	"time"
)

// PortResult is a TCP connection attempt.
type PortResult struct {
	Addr  string  `json:"addr"`
	Open  bool    `json:"open"`
	Ms    float64 `json:"ms,omitempty"`
	Error string  `json:"error,omitempty"` // refused, timed out, no route...
}

const portTimeout = 5 * time.Second

// Port tries to open a TCP connection to host:port and closes it at once.
func Port(ctx context.Context, host string, port int, emit Emit) (*PortResult, error) {
	if err := ValidHost(host); err != nil {
		return nil, err
	}
	if port < 1 || port > 65535 {
		return nil, errors.New("port must be 1 to 65535")
	}
	ip, err := resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(ip.String(), strconv.Itoa(port))
	emit(fmt.Sprintf("Connecting to %s (%s), TCP port %d", host, ip, port))
	res := &PortResult{Addr: addr}
	d := net.Dialer{Timeout: portTimeout}
	start := time.Now()
	c, err := d.DialContext(ctx, "tcp", addr)
	res.Ms = round2(ms(time.Since(start)))
	if err == nil {
		c.Close()
		res.Open = true
		emit(fmt.Sprintf("open: connected in %.1f ms", res.Ms))
		return res, nil
	}
	var ne net.Error
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		res.Error = "refused: the host answered, nothing listens on that port (or a firewall rejects it)"
	case errors.As(err, &ne) && ne.Timeout():
		res.Error = fmt.Sprintf("timed out after %s: a firewall drops the connection, or the host is down", portTimeout)
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		res.Error = "no route to the host"
	default:
		res.Error = err.Error()
	}
	emit("closed: " + res.Error)
	return res, nil
}
