package core

import (
	"fmt"
	"log"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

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
	attempts := 0
	return demoStartWithRecovery(server.Params["room"], func(room string) error {
		if attempts > 0 {
			time.Sleep(1500 * time.Millisecond)
		}
		attempts++
		return r.startAttempt(server, room, port, dns)
	})
}

// A fresh runtime and physical-interface binding are required for every retry.
func (r *DemoRunner) startAttempt(server subscription.Server, room string, port int, dns []string) error {
	if r.runtime != nil {
		return fmt.Errorf("Предыдущий запуск ДЕМО протокола ещё завершается")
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
		client.SetRoom(room), client.SetKey(server.Params["key"]),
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
		if client.Stop(5000) == nil || !client.IsRunning() {
			client.SetProtector(nil)
		} else {
			r.runtime = client
		}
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

// Keep an explicit initial ICE choice, then gather both UDP and TCP candidates,
// and finally retry TCP alone. Room identity and other query parameters survive.
func demoRoomForAttempt(room string, attempt int) string {
	if attempt == 0 {
		return room
	}
	parsed, err := url.Parse(room)
	if err != nil {
		return room
	}
	query := parsed.Query()
	mode := "both"
	if attempt == 2 {
		mode = "tcp"
	}
	query.Set("ice", mode)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func demoStartWithRecovery(room string, start func(string) error) error {
	for attempt := 0; attempt < 3; attempt++ {
		err := start(demoRoomForAttempt(room, attempt))
		if err == nil {
			return nil
		}
		message := strings.ToLower(err.Error())
		transient := (strings.Contains(message, "handshake") && strings.Contains(message, "timeout")) ||
			strings.Contains(message, "peer connection did not connect") ||
			strings.Contains(message, "peer connection failed") ||
			strings.Contains(message, strings.ToLower(mobile.ErrReadyTimeout.Error()))
		if !transient {
			return err
		}
		if attempt < 2 {
			log.Printf("[demo] повтор подключения после таймаута, попытка %d", attempt+2)
		}
	}
	return fmt.Errorf("ДЕМО протокол: сервер не ответил после трёх попыток. Попробуйте другую локацию или сеть")
}
