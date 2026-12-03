package vkturn

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestBootstrapOnlyTriesEligibleBackupVKLinks(t *testing.T) {
	limit := errors.New("VK rate limit")
	auth := &CallUnavailableError{Code: 960}
	legacyAuth := &CallUnavailableError{Code: 9005}
	for _, tc := range []struct {
		name      string
		firstErr  error
		secondErr error
		wantCalls int
		wantErr   error
	}{
		{name: "valid", wantCalls: 1},
		{name: "invalid link", firstErr: &CallUnavailableError{Code: 9008}, wantCalls: 2},
		{name: "rate limited", firstErr: limit, wantCalls: 1, wantErr: limit},
		{name: "guest accepted on backup", firstErr: auth, wantCalls: 2},
		{name: "guest rejected on primary and backup", firstErr: auth, secondErr: legacyAuth, wantCalls: 2, wantErr: legacyAuth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			links := []string{"first", "second", "third"}
			fetch := func(_ context.Context, link string, streamID int) (string, string, []string, error) {
				if calls >= len(links) || link != links[calls] || streamID != 100 {
					t.Fatalf("unexpected credential request for link %q, stream %d", link, streamID)
				}
				calls++
				if calls == 1 && tc.firstErr != nil {
					return "", "", nil, tc.firstErr
				}
				if calls == 2 && tc.secondErr != nil {
					return "", "", nil, tc.secondErr
				}
				return "user", "pass", []string{"example.test:3478"}, nil
			}
			selected, creds, err := getInitialCredentials(context.Background(), links, 100, fetch)
			if !errors.Is(err, tc.wantErr) || calls != tc.wantCalls {
				t.Fatalf("got %d credential requests, err %v", calls, err)
			}
			if err == nil && (selected != calls-1 || creds == nil || creds.CacheStreamID != 100) {
				t.Fatalf("wrong credentials for selected link %d", selected)
			}
		})
	}
}

func TestVKJoinParamUsesCurrentDomain(t *testing.T) {
	const hash = "example_Call-1"
	const want = "https://vk.ru/call/join/" + hash
	for _, input := range []string{hash, "https://vk.com/call/join/" + hash, want} {
		links := ParseHashes(input)
		if len(links) != 1 {
			t.Fatalf("parse %q: got %v, want one call hash", input, links)
		}
		for _, field := range []string{"link", "vk_join_link"} {
			params, err := url.ParseQuery(field + "=" + vkCallJoinParam(links[0]))
			if err != nil || params.Get(field) != want {
				t.Fatalf("%s from %q = %q, want %q (error: %v)", field, input, params.Get(field), want, err)
			}
		}
	}
}

func TestVKCallRequiringLoginStopsAnonymousStartup(t *testing.T) {
	for _, code := range []int{960, 9005} {
		resp := map[string]any{"error": map[string]any{"error_code": float64(code)}}
		err := vkCallsAPIError(resp)
		if callErr, ok := asCallUnavailableError(err); !ok || callErr.Code != code {
			t.Fatalf("code %d was not preserved: %v", code, err)
		}
		if message := initialCredentialsError(err).Error(); !strings.Contains(message, "VK запросил авторизацию") {
			t.Fatalf("code %d got generic message %q", code, message)
		}
	}
}

func TestBootstrapReturnsProvisioningFailureWithWorkersStillRunning(t *testing.T) {
	for _, tc := range []struct {
		response string
		want     error
	}{
		{response: "NOCONF", want: errConfigUnavailable},
		{response: "DENIED:device_mismatch", want: errConfigDenied},
	} {
		t.Run(tc.response, func(t *testing.T) {
			local, remote := net.Pipe()
			defer local.Close()
			go func() {
				defer remote.Close()
				buf := make([]byte, 64)
				if n, err := remote.Read(buf); err == nil && strings.HasPrefix(string(buf[:n]), "GETCONF:") {
					_, _ = remote.Write([]byte(tc.response))
				}
			}()
			_, err := RequestConfig(local, "9000", "device", "pass")
			if !errors.Is(err, tc.want) {
				t.Fatalf("request returned %v, want %v", err, tc.want)
			}
			c := &client{configCond: make(chan struct{}), done: make(chan struct{})}
			c.storeConfigResult("", err)
			if _, err := c.waitConfig(time.Second); !errors.Is(err, tc.want) {
				t.Fatalf("bootstrap returned %v, want %v", err, tc.want)
			}
		})
	}
}
