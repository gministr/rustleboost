//go:build !windows

package core

import "github.com/openlibrecommunity/olcrtc/mobile"

func demoSocketProtector() (mobile.SocketProtector, error) { return nil, nil }
