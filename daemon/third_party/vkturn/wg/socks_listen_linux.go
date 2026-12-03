//go:build linux

package wg

import (
	"context"
	"net"
	"syscall"
)

// transparentListen открывает SOCKS5 на адресе, которому ядро разрешает
// принимать чужие адреса источника.
//
// Без IP_TRANSPARENT сокет видит только соединения, отправленные ему лично.
// TPROXY же передаёт пакет, сохраняя исходный адрес клиента, и ядро считает
// такой пакет чужим — соединения до сокета не доходят. Наружу это выглядит
// так, что правило срабатывает (счётчик растёт), а клиент в ответ тишину.
func transparentListen(addr string) (net.Listener, error) {
	lc := net.ListenConfig{
		Control: func(_, _ string, c syscall.RawConn) error {
			var serr error
			if err := c.Control(func(fd uintptr) {
				serr = syscall.SetsockoptInt(int(fd), syscall.SOL_IP, syscall.IP_TRANSPARENT, 1)
			}); err != nil {
				return err
			}
			return serr
		},
	}
	// tcp4 — не описка: TPROXY передаёт перехваченный IPv4-пакет, и сокет
	// IPv6 его не получит. Сеть "tcp" на адресе 0.0.0.0 открывает сокет в
	// стеке IPv6, куда IPv4-пакеты с чужим адресом источника не попадают.
	return lc.Listen(context.Background(), "tcp4", addr)
}
