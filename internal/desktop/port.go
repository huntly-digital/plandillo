package desktop

import (
	"errors"
	"net"
	"strconv"
	"syscall"
)

// Listen binds 127.0.0.1 on the first of the preferred ports that is free, else on any free port. A preferred port
// counts as taken when another program listens on it at either loopback address: MCP clients reach the server as
// localhost, which may resolve to ::1 first.
// shortcut: on Windows a listener on [::1] alone is not detected (the error is WSAEADDRINUSE), fix with PLD-200.
func Listen(preferred ...int) (net.Listener, error) {
	for _, p := range preferred {
		if p <= 0 || p > 65535 {
			continue
		}
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err != nil {
			continue
		}
		ln6, err := net.Listen("tcp", net.JoinHostPort("::1", strconv.Itoa(p)))
		if err == nil {
			_ = ln6.Close()
		}
		if err == nil || !errors.Is(err, syscall.EADDRINUSE) { // a machine without IPv6 is not a clash
			return ln, nil
		}
		_ = ln.Close()
	}
	return net.Listen("tcp", "127.0.0.1:0")
}

// Port is the TCP port ln is bound to.
func Port(ln net.Listener) int {
	return ln.Addr().(*net.TCPAddr).Port
}
