package vkturn

// Туннель SRTP: транспорт vk-turn-proxy (anton48, GPL-3.0) вместо транспорта
// WDTT, а всё остальное — WireGuard в Go, SOCKS5, маршрутизация — то же, что у
// WDTT. Поэтому для приложения туннель выглядит как обычный WDTT: тот же
// SOCKS5, те же правила, тот же сторож.
//
// Отличия транспорта: пакеты оформлены как медиапоток звонка (DTLS-SRTP), а
// сервер раскладывает встречный поток по всем соединениям устройства и держит
// каждое ниже порога ограничителя VK. Устройство регистрируется на узле само:
// на каждом соединении уходит пакет с его ключом WireGuard и токеном подписки.

import (
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/cacggghp/vk-turn-proxy/pkg/proxy"
	"github.com/cacggghp/vk-turn-proxy/pkg/rbreg"
	"github.com/cacggghp/vk-turn-proxy/pkg/turnbind"

	"rustleboost/vkturn/wg"
)

// SRTPConfig — параметры туннеля SRTP.
type SRTPConfig struct {
	OwnedTURN *OwnedTURNConfig
	// Peer — адрес:порт сервера SRTP на узле.
	Peer string
	// VKHashes — хеши звонков VK через запятую, те же, что у WDTT.
	VKHashes string
	// Conns — число соединений (аллокаций).
	Conns int
	// UDP — UDP до релея вместо TCP.
	UDP bool
	// DevicePrivateKey — закрытый ключ WireGuard устройства, base64.
	DevicePrivateKey string
	// ServerPublicKey — открытый ключ WireGuard узла, base64.
	ServerPublicKey string
	// Token — токен подписки из каталога, для регистрации на узле.
	Token string
	// CredentialsDir — где держать кэш учёток VK.
	CredentialsDir string
	// MaxProcs — потоков Go: 0 — 4 (телефоны), < 0 — все ядра (компьютер).
	MaxProcs int
}

var errAborted = errors.New("запуск прерван")

// srtpProxy — транспорт поднятого туннеля SRTP; читается счётчиками в обход
// замка туннеля.
var srtpProxy atomic.Pointer[proxy.Proxy]

// StartSRTPTunnel поднимает транспорт SRTP и WireGuard с SOCKS5 над ним.
func StartSRTPTunnel(cfg SRTPConfig, options TunnelOptions) error {
	tunnelMu.Lock()
	defer tunnelMu.Unlock()
	defer clearAbort()
	if tunnel != nil {
		return errors.New("vkturn: туннель уже поднят")
	}
	if options.SocksPort == 0 {
		return errors.New("vkturn: не задан порт SOCKS5")
	}
	if options.ConfigTimeout <= 0 {
		options.ConfigTimeout = defaultConfigTimeout
	}

	devicePub, err := publicKeyOf(cfg.DevicePrivateKey)
	if err != nil {
		return fmt.Errorf("vkturn: ключ устройства: %w", err)
	}
	links := ParseHashes(cfg.VKHashes)
	var own *proxy.TURNCreds
	if cfg.OwnedTURN != nil {
		if err := cfg.OwnedTURN.validate(); err != nil {
			return err
		}
		own = &proxy.TURNCreds{Address: cfg.OwnedTURN.Address, Addresses: []string{cfg.OwnedTURN.Address}, Username: cfg.OwnedTURN.Username, Password: cfg.OwnedTURN.Password}
		links = []string{""}
	}
	if len(links) == 0 || cfg.Peer == "" {
		return errors.New("vkturn: нет звонков VK или адреса узла")
	}
	conns := cfg.Conns
	if conns <= 0 {
		conns = 30
	}
	if own != nil {
		conns = min(conns, 9)
	}

	startedAt := time.Now()
	deadline := startedAt.Add(options.ConfigTimeout)
	proxy.SetVKCookieAuth(false, "", nil)
	newProxy := func(link, cache string, relays []string) *proxy.Proxy {
		if own != nil {
			cache, relays = "", nil
		}
		p := proxy.NewProxy(proxy.Config{
			OwnedTURN:          own,
			PeerAddr:           cfg.Peer,
			VKLink:             vkCallJoinBase + link,
			UseDTLS:            true,
			UseUDP:             cfg.UDP || own != nil,
			UseSrtp:            true,
			NumConns:           conns,
			CredCachePath:      cache,
			ReturnCaptchaError: true,
			// Запас учёток втрое больше авторского (12 мест на 10 соединений):
			// при быстрой смене сервера места заняты учётками, которые релей ещё
			// держит после прошлых подключений, и свежую учётку брать некуда.
			CredPoolSize:   poolSizeFor(conns),
			RegisterPacket: rbreg.Packet(devicePub, cfg.Token),
			// Автор держит Go на двух потоках ради батареи — у него в Go только
			// транспорт. Здесь на тех же потоках ещё WireGuard и TCP-стек gVisor
			// всех соединений, и на двух потоках скорость упиралась в процессор.
			GOMAXPROCS:  maxProcs(cfg.MaxProcs),
			TurnServers: relays,
		})
		go func() {
			if err := p.Start(); err != nil {
				log.Printf("[SRTP] транспорт не поднялся: %v", err)
			}
		}()
		return p
	}

	relayMemory := srtpRelayMemory{dir: cfg.CredentialsDir}
	remembered := relayMemory.load(cfg.Peer, time.Now())
	var p *proxy.Proxy
	started := false
	defer func() {
		if !started && p != nil {
			p.StopWithTimeout(2 * time.Second)
		}
	}()

	// Ожидание первого живого соединения прерывается остановкой туннеля.
	abortCtx, abortCancelFn := context.WithCancel(context.Background())
	defer abortCancelFn()
	if !registerAbort(abortCancelFn) {
		return errors.New("vkturn: запуск прерван")
	}
	wait := func(p *proxy.Proxy, timeout time.Duration) error {
		ready := make(chan error, 1)
		go func() { ready <- p.WaitBootstrap(timeout) }()
		select {
		case err := <-ready:
			return err
		case <-abortCtx.Done():
			return errAborted
		}
	}

	var callErr *proxy.CallUnavailableError
	var captchaErr *proxy.CaptchaRequiredError
	tryLink := func(link, cache string, relays []string) error {
		if abortCtx.Err() != nil {
			return errAborted
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return context.DeadlineExceeded
		}
		p = newProxy(link, cache, relays)
		if own != nil {
			return wait(p, remaining)
		}
		err := wait(p, remaining/2)
		if err == nil || errors.Is(err, errAborted) || errors.As(err, &callErr) || errors.As(err, &captchaErr) {
			return err
		}
		// Если путь до узла не поднялся, сначала меняем релей для того же звонка.
		failed := p.TURNServerIP()
		p.StopWithTimeout(300 * time.Millisecond)
		if abortCtx.Err() != nil {
			return errAborted
		}
		remaining = time.Until(deadline)
		if remaining <= 0 {
			return err
		}
		var next []string
		if relays == nil {
			next = proxy.RelaysOutside(failed)
		}
		log.Printf("[SRTP] через релей %q узел %s не ответил, пробую другие (%d)", failed, cfg.Peer, len(next))
		p = newProxy(link, cache, next)
		err = wait(p, remaining)
		if err == nil {
			relayMemory.save(cfg.Peer, next, time.Now())
		}
		return err
	}

	// Прежняя версия выбирала последнюю ссылку. Сохраняем её первой попыткой,
	// чтобы использовать имеющийся кэш. Данные резервных ссылок храним отдельно.
	last := len(links) - 1
	guestBackup := false
	for i := last; i >= 0; i-- {
		var cache string
		if cfg.CredentialsDir != "" {
			name := "srtp-creds-pool.json"
			if i != last {
				hash := sha256.Sum256([]byte(links[i]))
				name = fmt.Sprintf("srtp-creds-pool-%x.json", hash[:8])
			}
			cache = filepath.Join(cfg.CredentialsDir, name)
		}
		err = tryLink(links[i], cache, remembered)
		if !errors.As(err, &callErr) || i == 0 || !tryAnotherVKCall(callErr.Code, &guestBackup) {
			break
		}
		p.StopWithTimeout(300 * time.Millisecond)
		p = nil
		remembered = nil
		log.Printf("[SRTP] VK отклонил ссылку (код %d), пробую следующую из каталога", callErr.Code)
	}
	switch {
	case errors.Is(err, errAborted):
		return errors.New("vkturn: запуск прерван")
	case errors.As(err, &callErr):
		return vkCallStartupError(callErr.Code)
	case errors.As(err, &captchaErr):
		return errors.New("vkturn: VK запросил проверку при получении данных TURN для SRTP")
	case err != nil:
		return fmt.Errorf("vkturn: транспорт SRTP: %w", err)
	}
	log.Printf("[SRTP] транспорт поднят через %d мс, соединений %d, %s до релея",
		time.Since(startedAt).Milliseconds(), conns, map[bool]string{true: "UDP", false: "TCP"}[cfg.UDP || own != nil])

	var dns []netip.Addr
	for _, s := range options.DNSServers {
		if a, err := netip.ParseAddr(s); err == nil {
			dns = append(dns, a)
		}
	}
	if len(dns) == 0 {
		dns = []netip.Addr{netip.MustParseAddr("1.1.1.1")}
	}
	wgConfig := wg.Config{
		PrivateKey:    cfg.DevicePrivateKey,
		Addresses:     []netip.Prefix{netip.PrefixFrom(rbreg.TunnelIP(devicePub), 32)},
		DNS:           dns,
		MTU:           1280,
		PeerPublicKey: cfg.ServerPublicKey,
		AllowedIPs:    []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")},
		Keepalive:     25,
	}
	wg.SetMaxConnections(options.MaxConnections)
	wg.SetSocksListenAddr(options.SocksAddr)
	var t *wg.Tunnel
	if options.Native() {
		// Адрес пира транспорту не нужен: пакеты уходят в релеи сами, — но без
		// адреса WireGuard не начнёт рукопожатие.
		endpoint := netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), 1)
		t, err = wg.StartNative(wgConfig, endpoint, turnbind.NewTURNBind(p), options.native())
	} else {
		t, err = wg.StartWithBind(wgConfig, options.SocksPort, wg.NewRouter(options.Routing),
			options.VerboseWireGuard, turnbind.NewTURNBind(p))
	}
	if err != nil {
		return err
	}
	tunnel = t
	srtpProxy.Store(p)
	started = true
	log.Printf("[SRTP] туннель готов через %d мс, адрес %s", time.Since(startedAt).Milliseconds(),
		rbreg.TunnelIP(devicePub))
	return nil
}

// stopSRTP снимает транспорт SRTP, если он поднят. Вызывается из StopTunnel
// после WireGuard; время даётся на сдачу аллокаций релею — тогда следующее
// подключение может сразу взять те же учётки.
func stopSRTP() {
	if p := srtpProxy.Swap(nil); p != nil {
		p.StopWithTimeout(4 * time.Second)
	}
}

// srtpStatistics — счётчики транспорта SRTP.
func srtpStatistics() (up, down int64, active int32, ok bool) {
	p := srtpProxy.Load()
	if p == nil {
		return 0, 0, 0, false
	}
	s := p.GetStats()
	return s.TxBytes, s.RxBytes, s.ActiveConns, true
}

func poolSizeFor(conns int) int {
	size := (conns*12 + 9) / 10
	if size < 12 {
		size = 12
	}
	return size
}

func publicKeyOf(privateB64 string) ([32]byte, error) {
	var out [32]byte
	raw, err := base64.StdEncoding.DecodeString(privateB64)
	if err != nil || len(raw) != 32 {
		return out, errors.New("ключ не 32 байта в base64")
	}
	key, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return out, err
	}
	copy(out[:], key.PublicKey().Bytes())
	return out, nil
}

func maxProcs(n int) int {
	if n == 0 {
		return 4
	}
	return n
}
