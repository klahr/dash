//go:build unix

package screenshot

import (
	"errors"
	"syscall"
	"testing"
)

// heldPort is a port on which nothing answers until the test ends. A port
// netutil.FreePort picked is free only when it returns: another test running beside
// this one may listen on it, and a server that never answers would seem to.
// Here a socket keeps the port bound (on 127.0.0.1 and ::1, where answers
// tries it) without listening on it, so no one else can listen there and a
// connection is refused.
func heldPort(t *testing.T) int {
	t.Helper()
	hold := func(family int, sa syscall.Sockaddr) (fd int, err error) {
		fd, err = syscall.Socket(family, syscall.SOCK_STREAM, 0)
		if err != nil {
			return -1, err
		}
		if err = syscall.Bind(fd, sa); err != nil {
			syscall.Close(fd)
			return -1, err
		}
		return fd, nil
	}
	for range 20 {
		v4, err := hold(syscall.AF_INET, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { syscall.Close(v4) })
		sa, err := syscall.Getsockname(v4)
		if err != nil {
			t.Fatal(err)
		}
		port := sa.(*syscall.SockaddrInet4).Port
		v6, err := hold(syscall.AF_INET6, &syscall.SockaddrInet6{Port: port, Addr: [16]byte{15: 1}})
		if errors.Is(err, syscall.EADDRINUSE) {
			continue // taken on ::1: try another port
		}
		if err == nil { // else no IPv6 here, and nothing listens on ::1
			t.Cleanup(func() { syscall.Close(v6) })
		}
		return port
	}
	t.Fatal("no port free on both 127.0.0.1 and ::1")
	return 0
}
