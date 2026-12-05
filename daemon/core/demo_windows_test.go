//go:build windows

package core

import (
	"golang.org/x/sys/windows"
	"net"
	"testing"
)

func TestDemoProtectsUnboundWindowsSockets(t *testing.T) {
	var data windows.WSAData
	if err := windows.WSAStartup(0x202, &data); err != nil {
		t.Fatal(err)
	}
	defer windows.WSACleanup()
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	index := 0
	for _, iface := range interfaces {
		if iface.Flags&net.FlagLoopback != 0 {
			index = iface.Index
			break
		}
	}
	if index == 0 {
		t.Fatal("loopback interface not found")
	}
	for _, tc := range []struct {
		name                   string
		family, kind, protocol int
	}{
		{"tcp4", windows.AF_INET, windows.SOCK_STREAM, windows.IPPROTO_TCP},
		{"udp4", windows.AF_INET, windows.SOCK_DGRAM, windows.IPPROTO_UDP},
		{"tcp6", windows.AF_INET6, windows.SOCK_STREAM, windows.IPPROTO_TCP},
		{"udp6", windows.AF_INET6, windows.SOCK_DGRAM, windows.IPPROTO_UDP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			socket, err := windows.Socket(tc.family, tc.kind, tc.protocol)
			if err != nil {
				t.Fatal(err)
			}
			defer windows.Closesocket(socket)
			family, err := demoSocketFamily(socket)
			if err != nil || family != int32(tc.family) {
				t.Fatalf("family=%d err=%v", family, err)
			}
			if !demoInterface(index).Protect(int(socket)) {
				t.Fatal("failed to protect unbound socket")
			}
		})
	}
}
