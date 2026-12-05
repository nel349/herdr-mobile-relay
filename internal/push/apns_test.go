package push

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestAPNSManagerRegisterPersistAndUnregister(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewAPNSManager(dir, "", nil)
	if err != nil {
		t.Fatalf("NewAPNSManager: %v", err)
	}

	token := strings.Repeat("ab", 32)
	if err := mgr.Register(APNSRegistration{
		Token:           strings.ToUpper(token),
		Environment:     "production",
		BundleID:        "com.nel349.whistle",
		DeviceID:        "dev-1",
		CredentialID:    "cred-1",
		NotifyNeedsYou:  true,
		NotifyFinished:  false,
		ShowSessionName: true,
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	reloaded, err := NewAPNSManager(dir, "", nil)
	if err != nil {
		t.Fatalf("reload NewAPNSManager: %v", err)
	}
	regs := reloaded.Registrations()
	if len(regs) != 1 || regs[0].Token != token || regs[0].CredentialID != "cred-1" {
		t.Fatalf("unexpected reloaded registrations: %+v", regs)
	}

	if err := reloaded.Unregister(token, "dev-1"); err != nil {
		t.Fatalf("Unregister: %v", err)
	}
	if len(reloaded.Registrations()) != 0 {
		t.Fatalf("expected 0 registrations after unregister, got %d", len(reloaded.Registrations()))
	}
}

func TestAPNSManagerRejectsInvalidTokens(t *testing.T) {
	mgr, err := NewAPNSManager(t.TempDir(), "", nil)
	if err != nil {
		t.Fatalf("NewAPNSManager: %v", err)
	}
	if err := mgr.Register(APNSRegistration{Token: "not-hex", Environment: "production"}); err == nil {
		t.Fatal("expected error for invalid hex token")
	}
	if err := mgr.Register(APNSRegistration{Token: strings.Repeat("aa", 32), Environment: "staging"}); err == nil {
		t.Fatal("expected error for invalid environment")
	}
}

func TestAPNSManagerSendTransitionAndPrunes410(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewAPNSManager(dir, "https://apns.example.com/", nil)
	if err != nil {
		t.Fatalf("NewAPNSManager: %v", err)
	}

	goodToken := strings.Repeat("11", 32)
	staleToken := strings.Repeat("22", 32)
	mutedFinishedToken := strings.Repeat("33", 32)

	for _, reg := range []APNSRegistration{
		{Token: goodToken, Environment: "production", DeviceID: "d1", CredentialID: "cred-1", NotifyNeedsYou: true, NotifyFinished: true, ShowSessionName: true},
		{Token: staleToken, Environment: "sandbox", DeviceID: "d2", CredentialID: "cred-2", NotifyNeedsYou: true, NotifyFinished: true, ShowSessionName: false},
		{Token: mutedFinishedToken, Environment: "production", DeviceID: "d3", CredentialID: "cred-3", NotifyNeedsYou: true, NotifyFinished: false, ShowSessionName: true},
	} {
		if err := mgr.Register(reg); err != nil {
			t.Fatalf("Register: %v", err)
		}
	}

	var mu sync.Mutex
	var received []apnsGatewayPayload
	mgr.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != "https://apns.example.com/v1/push" {
				t.Errorf("unexpected endpoint: %s", r.URL.String())
			}
			var payload apnsGatewayPayload
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode payload: %v", err)
			}
			mu.Lock()
			received = append(received, payload)
			mu.Unlock()

			status := http.StatusOK
			if payload.Token == staleToken {
				status = http.StatusGone
			}
			return &http.Response{
				StatusCode: status,
				Body:       io.NopCloser(strings.NewReader(`{}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	mgr.SendTransition(context.Background(), APNSTransitionEvent{
		PaneID:      "w1:p5",
		SessionName: "whistle-app",
		Hostname:    "MB-Mamalon",
		Kind:        "finished",
	})

	mu.Lock()
	gotCount := len(received)
	mu.Unlock()
	if gotCount != 2 {
		t.Fatalf("expected 2 deliveries for finished event (skipping mutedFinishedToken), got %d", gotCount)
	}

	// Verify privacy toggle (ShowSessionName=false hides session name) and 410 pruning.
	for _, p := range received {
		if p.Token == goodToken && p.Title != "whistle-app finished" {
			t.Fatalf("expected session name in title, got %q", p.Title)
		}
		if p.Token == staleToken && p.Title != "A session finished" {
			t.Fatalf("expected hidden session name in title, got %q", p.Title)
		}
		if p.Pane != "w1:p5" || p.CollapseID != "whistle-w1:p5" {
			t.Fatalf("unexpected routing fields: %+v", p)
		}
	}

	remaining := mgr.Registrations()
	if len(remaining) != 2 {
		t.Fatalf("expected stale 410 token pruned (2 remaining), got %d", len(remaining))
	}
	for _, reg := range remaining {
		if reg.Token == staleToken {
			t.Fatal("stale token was not pruned after HTTP 410")
		}
	}
}
