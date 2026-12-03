//go:build !linux

package wg

import "net"

// transparentListen на не-Linux системах — обычный слушатель: перехвата
// TPROXY там нет, а расширение туннеля подключается к петлевому адресу.
func transparentListen(addr string) (net.Listener, error) {
	return net.Listen("tcp", addr)
}
