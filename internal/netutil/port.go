package netutil

import (
	"math/rand/v2"
	"net"
)

// Ports FreePort picks from: below the ranges the systems hand out for
// port 0 (Linux 32768–60999, macOS and Windows 49152–65535), and above the
// ports dev servers usually take for themselves.
const (
	portLow  = 20000
	portHigh = 32000
)

// FreePort is a TCP port free on 127.0.0.1 now, for a server another
// process starts later with $PORT. Nothing holds it meanwhile, so it comes
// from outside the range the system gives to listeners on port 0: one
// picked there could be handed to another program in the time the server
// takes to start (macOS hands them out in order), and the server would
// fail while the other program answers in its place. When no port there
// is free, it falls back to one the system picks.
func FreePort() (int, error) {
	for range 50 {
		port := portLow + rand.IntN(portHigh-portLow)
		l, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
		if err == nil {
			l.Close()
			return port, nil
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}
