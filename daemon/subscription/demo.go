package subscription

import (
	"crypto/sha256"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const EngineDemo = "demo"

var demoLinkPattern = regexp.MustCompile(`^olcrtc://mtslink\?vp8channel(?:<channel=([a-z0-9][a-z0-9_-]{0,31})>)?@(https://[^#]+)#([0-9a-fA-F]{64})(?:\$(.*))?$`)
var demoRoomPath = regexp.MustCompile(`^/j/[0-9]{1,20}/[0-9]{1,20}/?$`)

func parseDemo(raw string) (Server, error) {
	fields := demoLinkPattern.FindStringSubmatch(raw)
	if fields == nil {
		return Server{}, fmt.Errorf("неверный профиль ДЕМО протокола")
	}
	room, err := url.Parse(fields[2])
	if err != nil || room.User != nil || !demoRoomPath.MatchString(room.Path) ||
		(room.Hostname() != "my.mts-link.ru" && room.Hostname() != "my.webinar.ru") ||
		(room.Port() != "" && room.Port() != "443") {
		return Server{}, fmt.Errorf("неверная комната ДЕМО протокола")
	}
	name, err := url.PathUnescape(fields[4])
	if err != nil {
		return Server{}, fmt.Errorf("неверное название ДЕМО протокола")
	}
	if name == "" {
		name = "ДЕМО протокол"
	}
	country, flag := guessCountry(name, room.Hostname())
	digest := sha256.Sum256([]byte(strings.TrimSuffix(room.Path, "/") + "#" + fields[1]))
	return Server{ID: fmt.Sprintf("demo-%x", digest[:12]), Name: name, Protocol: "ДЕМО протокол", Address: room.Hostname(), Port: 443,
		Engine: EngineDemo, Group: GroupRustleBoost, Country: country, Flag: flag,
		Params: map[string]string{"room": room.String(), "channel": fields[1], "key": fields[3]}}, nil
}
