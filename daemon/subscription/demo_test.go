package subscription

import (
	"strings"
	"testing"
)

func TestDemoCatalogRoutesRemainDistinct(t *testing.T) {
	key := strings.Repeat("a1", 32)
	link := "olcrtc://mtslink?vp8channel<channel=rb-pl>@https://my.mts-link.ru/j/100/200#" + key + "$%D0%9F%D0%BE%D0%BB%D1%8C%D1%88%D0%B0"
	servers, err := Parse([]byte(link + "\n" + strings.ReplaceAll(link, "rb-pl", "rb-fi")))
	if err != nil || len(servers) != 2 {
		t.Fatalf("catalog decode: %v, routes %d", err, len(servers))
	}
	if servers[0].Engine != EngineDemo || servers[0].Name != "Польша" || servers[0].Params["key"] != key || servers[0].Params["channel"] != "rb-pl" {
		t.Fatal("profile parameters were lost")
	}
	if servers[0].ID == servers[1].ID {
		t.Fatal("channels share an identifier")
	}
	if _, err := parseDemo(strings.ReplaceAll(link, "my.mts-link.ru", "example.com")); err == nil {
		t.Fatal("unexpected carrier accepted")
	}
}
