//go:build windows

package core

import (
	"fmt"
	"math/bits"
	"net"

	"github.com/openlibrecommunity/olcrtc/mobile"
	"github.com/vpnclient/daemon/config"
	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

type demoInterface uint32

// Winsock uses option 31 for both address families, as in WireGuard's Windows bind.
const demoUnicastInterfaceOption = 31

func (index demoInterface) Protect(fd int) bool {
	socket := windows.Handle(fd)
	address, err := windows.Getsockname(socket)
	if err != nil {
		return false
	}
	switch address.(type) {
	case *windows.SockaddrInet4:
		return windows.SetsockoptInt(socket, windows.IPPROTO_IP, demoUnicastInterfaceOption, int(bits.ReverseBytes32(uint32(index)))) == nil
	case *windows.SockaddrInet6:
		return windows.SetsockoptInt(socket, windows.IPPROTO_IPV6, demoUnicastInterfaceOption, int(index)) == nil
	default:
		return false
	}
}

func demoSocketProtector() (mobile.SocketProtector, error) {
	routes := &windowsRoutes{}
	if iface, err := net.InterfaceByName(config.TunAdapterName); err == nil {
		routes.tun, _ = winipcfg.LUIDFromIndex(uint32(iface.Index))
	}
	gateway, ok := routes.gateway()
	if !ok {
		return nil, fmt.Errorf("Физическая сеть недоступна")
	}
	iface, err := winipcfg.LUID(gateway.Iface).IPInterface(windows.AF_INET)
	if err != nil {
		return nil, fmt.Errorf("Не удалось определить физический интерфейс")
	}
	return demoInterface(iface.InterfaceIndex), nil
}
