package core

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/openlibrecommunity/olcrtc/mobile"
	"github.com/vpnclient/daemon/subscription"
)

type DemoRunner struct {
	mu      sync.Mutex
	runtime *mobile.Runtime
}

var demoErrorDetails = regexp.MustCompile(`(?i)(?:https?|wss?)://\S+|mts[ -]?link|olcrtc|[a-f0-9]{24,}`)

func (r *DemoRunner) Start(server subscription.Server, port int, dns []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runtime != nil {
		return fmt.Errorf("ДЕМО протокол уже запущен")
	}
	protector, err := demoSocketProtector()
	if err != nil {
		return err
	}
	client := mobile.New()
	resolvers := make([]string, 0, len(dns)+1)
	for _, address := range dns {
		if strings.Contains(address, ":") {
			address = "[" + address + "]"
		}
		resolvers = append(resolvers, address+":53")
	}
	resolvers = append(resolvers, "1.1.1.1:53")
	for _, err := range []error{client.SetProvider("mtslink"), client.SetTransport("vp8channel"),
		client.SetRoom(server.Params["room"]), client.SetKey(server.Params["key"]),
		client.SetDNS(strings.Join(resolvers, ",")), client.SetSocksPort(port), client.SetSocksListenHost("127.0.0.1")} {
		if err != nil {
			return fmt.Errorf("Профиль ДЕМО протокола некорректен")
		}
	}
	client.SetChannel(server.Params["channel"])
	client.SetDeviceID(GetHWIDInfo().HWID)
	client.SetUDP(true)
	client.SetProtector(protector)
	if err := client.Start(); err != nil {
		client.SetProtector(nil)
		return fmt.Errorf("ДЕМО протокол: %s", demoErrorDetails.ReplaceAllString(err.Error(), "[скрыто]"))
	}
	r.runtime = client
	if err := client.WaitReady(45_000); err != nil {
		if client.Stop(5000) == nil || !client.IsRunning() {
			client.SetProtector(nil)
			r.runtime = nil
		}
		return fmt.Errorf("ДЕМО протокол: %s", demoErrorDetails.ReplaceAllString(err.Error(), "[скрыто]"))
	}
	return nil
}

func (r *DemoRunner) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runtime == nil {
		return
	}
	if r.runtime.Stop(5000) == nil || !r.runtime.IsRunning() {
		r.runtime.SetProtector(nil)
		r.runtime = nil
	}
}

func (r *DemoRunner) IsRunning() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runtime != nil && r.runtime.IsRunning()
}
