package core

import (
	"encoding/json"
	"testing"

	"github.com/vpnclient/daemon/subscription"
)

func wdttServer() subscription.Server {
	return subscription.Server{
		Address: "151.243.208.197", Port: 56000,
		Engine: subscription.EngineWdtt,
		Params: map[string]string{"password": "p", "hashes": "h1,h2", "workers": "16", "obfs": "audio"},
	}
}

func TestWarpConfigCarriesWdttTransport(t *testing.T) {
	server := wdttServer()
	server.Params["rbturn"] = "profile+test"
	raw, err := warpConfigJSON(t.TempDir(), server, 21080, "device-1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["socksPort"].(float64) != 21080 {
		t.Fatalf("порт SOCKS: %v", cfg["socksPort"])
	}
	transport := cfg["transport"].(map[string]any)
	if transport["peerAddress"] != "151.243.208.197:56000" {
		t.Fatalf("адрес узла: %v", transport["peerAddress"])
	}
	if transport["vkHashes"] != "h1,h2" || transport["deviceId"] != "device-1" {
		t.Fatalf("транспорт: %v", transport)
	}
	if transport["ownedTurnProfile"] != "profile+test" {
		t.Fatal("профиль TURN потерян при сборке конфигурации WARP")
	}
	if transport["captchaMode"] != "rjs" {
		t.Fatalf("капча: %v", transport["captchaMode"])
	}
}

func TestWdttConfigRecoversOwnedTURNFromSavedLink(t *testing.T) {
	server := wdttServer()
	server.RawURI = "wdtt://p@151.243.208.197:56000?hashes=h1,h2&rbturn=profile%2Btest"
	cfg, err := wdttTransportConfig(t.TempDir(), server, "device-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if cfg["ownedTurnProfile"] != "profile+test" {
		t.Fatal("профиль TURN потерян при загрузке сохранённой ссылки")
	}
}

func TestWarpRejectsTransportWithoutCredentials(t *testing.T) {
	bad := wdttServer()
	bad.Params = map[string]string{"hashes": "h1"}
	if _, err := warpConfigJSON(t.TempDir(), bad, 21080, "d", false, nil); err == nil {
		t.Fatal("транспорт без пароля принят")
	}
}

func TestWarpRejectsNonWdttTransport(t *testing.T) {
	if _, err := warpConfigJSON(t.TempDir(), subscription.WarpServer(), 21080, "d", false, nil); err == nil {
		t.Fatal("пункт WARP принят как транспорт")
	}
}
