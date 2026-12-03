package core

// Движок WARP внутри демона.
//
// Встроенное ядро (third_party/warpcore) поднимает WDTT и поверх него WARP и
// открывает SOCKS5 на порту, который ждёт sing-box, — то же место, где раньше
// сидел Xray. Здесь только сборка конфигурации и жизненный цикл.

import (
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/vpnclient/daemon/subscription"
	"rustleboost/rustlecore"
)

const (
	warpRegisterURL = "https://auth.lindavpn.com/v1/warp/register"
	// warpMTU — внутренний MTU; см. wg.ChainedMTU в общем ядре.
	warpMTU = 1200
	// wdttMaxConnections — предел соединений; на ПК памяти хватает с запасом.
	wdttMaxConnections = 512
	// wdttDefaultWorkers и wdttDefaultObfs — то, что приложение берёт по умолчанию.
	wdttDefaultWorkers = 24
	wdttDefaultObfs    = "audio"
)

// WarpRunner держит запущенный WARP. Один на демон: сокет SOCKS один.
type WarpRunner struct {
	mu      sync.Mutex
	running bool
}

// Start поднимает WARP через WDTT-сервер transport на порту socksPort.
// Блокирует поток: регистрация и поднятие WDTT занимают секунды.
// extra дополняет конфигурацию WARP (прямой путь: интерфейс, адреса, правила).
func (r *WarpRunner) Start(dataDir string, transport subscription.Server, socksPort int, deviceID string, verbose bool, extra map[string]any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running {
		return fmt.Errorf("warp: уже запущен")
	}

	cfg, err := warpConfigJSON(dataDir, transport, socksPort, deviceID, verbose, extra)
	if err != nil {
		return err
	}
	if err := rustlecore.WarpStart(cfg); err != nil {
		return err
	}
	r.running = true
	return nil
}

// Stop снимает WARP и WDTT. Безопасно вызывать и без запуска.
func (r *WarpRunner) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.running && !rustlecore.WarpIsRunning() {
		return
	}
	rustlecore.WarpStop()
	r.running = false
}

// IsRunning — поднят ли WARP. Сторож опрашивает его, как Xray.
func (r *WarpRunner) IsRunning() bool {
	return rustlecore.WarpIsRunning()
}

// warpConfigJSON собирает конфигурацию для ядра: WARP и вложенный WDTT.
func warpConfigJSON(dataDir string, transport subscription.Server, socksPort int, deviceID string, verbose bool, extra map[string]any) (string, error) {
	if transport.Engine != subscription.EngineWdtt {
		return "", fmt.Errorf("warp: транспорт не WDTT")
	}
	wdtt, err := wdttTransportConfig(dataDir, transport, deviceID, verbose)
	if err != nil {
		return "", err
	}
	cfg := map[string]any{
		"socksPort":   socksPort,
		"stateDir":    filepath.Join(dataDir, "warp"),
		"routing":     []any{},
		"mtu":         warpMTU,
		"verbose":     verbose,
		"registerUrl": warpRegisterURL,
		"registerKey": subscription.CatalogAppKey,
		"transport":   wdtt,
	}
	for key, value := range extra {
		cfg[key] = value
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// wdttTransportConfig — конфигурация WDTT в формате ядра (vkturn.Config).
// Капча: rjs — решение через Go без окна; при неудаче ядро откатывается на
// WebView-капчу, которой на ПК нет, и тогда подключение честно сообщит об ошибке.
func wdttTransportConfig(dataDir string, transport subscription.Server, deviceID string, verbose bool) (map[string]any, error) {
	p := transport.Params
	password := p["password"]
	hashes := p["hashes"]
	if password == "" || hashes == "" {
		return nil, fmt.Errorf("wdtt: в ссылке нет пароля или хешей")
	}
	workers := wdttDefaultWorkers
	if w, err := strconv.Atoi(p["workers"]); err == nil && w > 0 {
		workers = w
	}
	obfs := p["obfs"]
	if obfs == "" {
		obfs = wdttDefaultObfs
	}
	// Кеш учётных данных релеев ВК: папку на iOS создаёт приложение, здесь —
	// служба. Без неё кеш не сохранялся, и каждое подключение заново шло к ВК.
	credentialsDir := filepath.Join(dataDir, "wdtt-credentials")
	_ = os.MkdirAll(credentialsDir, 0o700)
	cfg := map[string]any{
		"peerAddress":    fmt.Sprintf("%s:%d", transport.Address, transport.Port),
		"vkHashes":       hashes,
		"password":       password,
		"deviceId":       deviceID,
		"socksPort":      0, // подменяется ядром на свободный порт
		"workers":        workers,
		"obfsMode":       obfs,
		"captchaMode":    "rjs",
		"credentialsDir": credentialsDir,
		"maxConnections": wdttMaxConnections,
		"verbose":        verbose,
	}
	if v := p["turnHost"]; v != "" {
		cfg["turnHost"] = v
	}
	if v := p["turnPort"]; v != "" {
		cfg["turnPort"] = v
	}
	profile := p["rbturn"]
	if profile == "" && transport.RawURI != "" {
		// Старые версии сохраняли исходную ссылку, но пропускали rbturn.
		if uri, err := url.Parse(transport.RawURI); err == nil && uri.Scheme == "wdtt" {
			profile = uri.Query().Get("rbturn")
		}
	}
	if profile != "" {
		cfg["ownedTurnProfile"] = profile
	}
	if v := p["relays"]; v != "" {
		cfg["relays"] = v
	}
	// SRTP: тот же узел, другой порт; устройство регистрируется на узле само.
	// На компьютере ни потолка памяти, ни экономии батареи: предел
	// соединений транспорта и все ядра процессора.
	if port, err := strconv.Atoi(p["srtp"]); err == nil && port > 0 && p["srtpkey"] != "" && p["srtptok"] != "" {
		if key, err := srtpDeviceKey(dataDir); err == nil {
			cfg["srtpPeer"] = fmt.Sprintf("%s:%d", transport.Address, port)
			cfg["srtpPublicKey"] = p["srtpkey"]
			cfg["srtpToken"] = p["srtptok"]
			cfg["srtpConns"] = srtpConnections
			cfg["srtpMaxProcs"] = -1
			cfg["devicePrivateKey"] = key
		} else {
			log.Printf("[wdtt] ключ устройства для SRTP недоступен, иду через WDTT: %v", err)
		}
	}
	return cfg, nil
}

// srtpConnections — соединений SRTP на Windows: предел транспорта. Одна
// аллокация VK держит около 2 Мбит/с.
const srtpConnections = 120

// srtpDeviceKey — постоянный ключ WireGuard устройства для узлов SRTP: узел
// заводит устройство по нему и вычисляет из него адрес, поэтому ключ
// создаётся один раз и хранится в папке данных.
func srtpDeviceKey(dataDir string) (string, error) {
	path := filepath.Join(dataDir, "srtp-device.key")
	if raw, err := os.ReadFile(path); err == nil {
		if key := strings.TrimSpace(string(raw)); len(key) == 44 {
			return key, nil
		}
	}
	key := rustlecore.SRTPGenerateDeviceKey()
	if key == "" {
		return "", fmt.Errorf("не удалось создать ключ")
	}
	if err := os.WriteFile(path, []byte(key), 0o600); err != nil {
		return "", err
	}
	return key, nil
}
