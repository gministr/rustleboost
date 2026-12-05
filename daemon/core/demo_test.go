package core

import (
	"errors"
	"github.com/openlibrecommunity/olcrtc/mobile"
	"net/url"
	"strings"
	"testing"
)

func TestDemoRecoversHandshakeWithBothCandidates(t *testing.T) {
	calls := 0
	err := demoStartWithRecovery("https://example.test/j/1/2?ice=tcp&keep=value", func(room string) error {
		calls++
		u, _ := url.Parse(room)
		if u.Path != "/j/1/2" || u.Query().Get("keep") != "value" || len(u.Query()["ice"]) != 1 {
			t.Fatalf("room changed: %s", room)
		}
		if calls == 1 {
			return errors.New("handshake: read welcome: timeout")
		}
		if u.Query().Get("ice") != "both" {
			t.Fatalf("missing fallback: %s", room)
		}
		return nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestDemoRetriesAreBounded(t *testing.T) {
	calls := 0
	err := demoStartWithRecovery("https://example.test/j/1/2", func(room string) error {
		calls++
		if calls == 3 {
			u, _ := url.Parse(room)
			if u.Query().Get("ice") != "tcp" {
				t.Fatal("last attempt must try TCP")
			}
		}
		return errors.New("HANDSHAKE: timeout")
	})
	if calls != 3 || err == nil || !strings.Contains(err.Error(), "трёх попыток") {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestDemoDoesNotRetryInvalidConfiguration(t *testing.T) {
	calls := 0
	invalid := errors.New("invalid key")
	err := demoStartWithRecovery("https://example.test/j/1/2", func(string) error { calls++; return invalid })
	if calls != 1 || err != invalid {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestDemoRecoversICEConnectionFailure(t *testing.T) {
	calls := 0
	err := demoStartWithRecovery("https://example.test/j/1/2", func(room string) error {
		calls++
		if calls == 1 {
			return errors.New("connect stream: peer connection did not connect")
		}
		u, _ := url.Parse(room)
		if u.Query().Get("ice") != "both" {
			t.Fatal("missing ICE fallback")
		}
		return nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestDemoRecoversReadinessTimeout(t *testing.T) {
	calls := 0
	err := demoStartWithRecovery("https://example.test/j/1/2", func(string) error {
		calls++
		if calls == 1 {
			return mobile.ErrReadyTimeout
		}
		return nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}
