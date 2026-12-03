package proxy

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

func TestBootstrapReturnsTerminalVKError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "invalid call", err: &CallUnavailableError{Code: 9008}},
		{name: "guest access disabled", err: &CallUnavailableError{Code: 960}},
		{name: "captcha without UI", err: &CaptchaRequiredError{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProxy(Config{PeerAddr: "127.0.0.1:3478", ReturnCaptchaError: true})
			t.Cleanup(p.Stop)
			var attempts atomic.Int32
			p.sessionHook = func(context.Context, int) error {
				attempts.Add(1)
				return tc.err
			}
			if err := p.startConnections(); !errors.Is(err, tc.err) || attempts.Load() != 1 {
				t.Fatalf("err = %v, attempts = %d, want %v after one attempt", err, attempts.Load(), tc.err)
			}
		})
	}
}

func TestVKCallRequiringLoginIsTerminal(t *testing.T) {
	for _, code := range []int{960, 9005} {
		resp := map[string]any{"error": map[string]any{"error_code": float64(code)}}
		if err := fatalCallError(resp); err == nil || err.Code != code {
			t.Fatalf("code %d was not preserved: %v", code, err)
		}
	}
}
