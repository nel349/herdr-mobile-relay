package push

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// APNSRegistration stores one iOS device's APNs token and notification preferences.
type APNSRegistration struct {
	Token           string    `json:"token"`
	Environment     string    `json:"environment"` // "production" or "sandbox"
	BundleID        string    `json:"bundle_id,omitempty"`
	DeviceID        string    `json:"device_id,omitempty"`
	CredentialID    string    `json:"credential_id,omitempty"`
	NotifyNeedsYou  bool      `json:"notify_needs_you"`
	NotifyFinished  bool      `json:"notify_finished"`
	ShowSessionName bool      `json:"show_session_name"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// APNSTransitionEvent describes an agent state transition eligible for native iOS APNs push.
type APNSTransitionEvent struct {
	PaneID      string
	SessionName string
	Hostname    string
	Kind        string // "approval", "question", "finished"
	// Title and Body, when set, are said instead of the words for Kind (an agent-mail pick).
	Title string
	Body  string
}

type apnsGatewayPayload struct {
	Token       string `json:"token"`
	Environment string `json:"environment"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	Pane        string `json:"pane"`
	Relay       string `json:"relay,omitempty"`
	Kind        string `json:"kind"`
	CollapseID  string `json:"collapse_id,omitempty"`
}

type apnsStoreFile struct {
	Registrations []APNSRegistration `json:"registrations"`
}

// APNSManager persists registered iOS APNs tokens and forwards transition alerts to the stateless
// Whistle APNs gateway (WHISTLE_APNS_GATEWAY) without holding Apple signing keys on the laptop.
type APNSManager struct {
	mu            sync.Mutex
	path          string
	gatewayURL    string
	gatewayToken  string
	registrations []APNSRegistration
	logger        *slog.Logger
	httpClient    *http.Client
}

func NewAPNSManager(pushDir, gatewayURL string, logger *slog.Logger) (*APNSManager, error) {
	return NewAPNSManagerWithToken(pushDir, gatewayURL, "", logger)
}

func NewAPNSManagerWithToken(pushDir, gatewayURL, gatewayToken string, logger *slog.Logger) (*APNSManager, error) {
	if err := os.MkdirAll(pushDir, 0o700); err != nil {
		return nil, fmt.Errorf("create apns push dir: %w", err)
	}
	if logger == nil {
		logger = slog.Default()
	}
	m := &APNSManager{
		path:         filepath.Join(pushDir, "apns_tokens.json"),
		gatewayURL:   strings.TrimRight(strings.TrimSpace(gatewayURL), "/"),
		gatewayToken: strings.TrimSpace(gatewayToken),
		logger:       logger,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	if err := m.load(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *APNSManager) GatewayConfigured() bool {
	return m.gatewayURL != ""
}

func (m *APNSManager) Register(reg APNSRegistration) error {
	reg.Token = strings.ToLower(strings.TrimSpace(reg.Token))
	reg.Environment = strings.ToLower(strings.TrimSpace(reg.Environment))
	reg.BundleID = strings.TrimSpace(reg.BundleID)
	reg.DeviceID = strings.TrimSpace(reg.DeviceID)
	reg.CredentialID = strings.TrimSpace(reg.CredentialID)

	if err := validateAPNSRegistration(reg); err != nil {
		return err
	}
	reg.UpdatedAt = time.Now().UTC()

	m.mu.Lock()
	defer m.mu.Unlock()

	replaced := false
	for i := range m.registrations {
		if m.registrations[i].Token == reg.Token {
			m.registrations[i] = reg
			replaced = true
			break
		}
	}
	if !replaced {
		m.registrations = append(m.registrations, reg)
	}
	return m.saveLocked()
}

func (m *APNSManager) Unregister(token, deviceID string) error {
	normalized := strings.ToLower(strings.TrimSpace(token))
	deviceID = strings.TrimSpace(deviceID)
	if normalized == "" {
		return errors.New("token is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	kept := m.registrations[:0]
	changed := false
	for _, existing := range m.registrations {
		if existing.Token == normalized && (deviceID == "" || existing.DeviceID == "" || existing.DeviceID == deviceID) {
			changed = true
			continue
		}
		kept = append(kept, existing)
	}
	m.registrations = kept
	if !changed {
		return nil
	}
	return m.saveLocked()
}

func (m *APNSManager) UnregisterDevice(deviceID string) error {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	kept := m.registrations[:0]
	changed := false
	for _, existing := range m.registrations {
		if existing.DeviceID == deviceID {
			changed = true
			continue
		}
		kept = append(kept, existing)
	}
	m.registrations = kept
	if !changed {
		return nil
	}
	return m.saveLocked()
}

func (m *APNSManager) Registrations() []APNSRegistration {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]APNSRegistration, len(m.registrations))
	copy(out, m.registrations)
	return out
}

// SendTransition delivers a transition alert to every registered iOS device whose preferences match.
// Any token rejected by the gateway with HTTP 410 (APNs Unregistered) is automatically removed.
func (m *APNSManager) SendTransition(ctx context.Context, event APNSTransitionEvent) {
	if m.gatewayURL == "" || strings.TrimSpace(event.PaneID) == "" {
		return
	}
	targets := m.matchingRegistrations(event.Kind)
	if len(targets) == 0 {
		return
	}

	endpoint := m.gatewayURL + "/v1/push"
	var wg sync.WaitGroup
	for _, reg := range targets {
		wg.Add(1)
		go func(target APNSRegistration) {
			defer wg.Done()
			m.deliverOne(ctx, endpoint, target, event)
		}(reg)
	}
	wg.Wait()
}

func (m *APNSManager) matchingRegistrations(kind string) []APNSRegistration {
	m.mu.Lock()
	defer m.mu.Unlock()
	var matched []APNSRegistration
	for _, reg := range m.registrations {
		switch kind {
		case "approval", "question":
			if !reg.NotifyNeedsYou {
				continue
			}
		case "finished":
			if !reg.NotifyFinished {
				continue
			}
		default:
			continue
		}
		matched = append(matched, reg)
	}
	return matched
}

func (m *APNSManager) deliverOne(ctx context.Context, endpoint string, reg APNSRegistration, event APNSTransitionEvent) {
	title, body := buildAPNSAlertCopy(event, reg.ShowSessionName)
	payload := apnsGatewayPayload{
		Token:       reg.Token,
		Environment: reg.Environment,
		Title:       title,
		Body:        body,
		Pane:        event.PaneID,
		Relay:       reg.CredentialID,
		Kind:        event.Kind,
		CollapseID:  "whistle-" + event.PaneID,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		m.logger.Warn("apns push marshal failed", "pane_id", event.PaneID, "error", err)
		return
	}

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		m.logger.Warn("apns push request build failed", "pane_id", event.PaneID, "error", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if m.gatewayToken != "" {
		req.Header.Set("Authorization", "Bearer "+m.gatewayToken)
	}

	resp, err := m.httpClient.Do(req)
	if err != nil {
		m.logger.Warn("apns push delivery failed", "pane_id", event.PaneID, "error", err)
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode == http.StatusGone {
		m.logger.Info("removing unregistered apns token after gateway 410", "device_id", reg.DeviceID)
		if rmErr := m.Unregister(reg.Token, ""); rmErr != nil {
			m.logger.Warn("failed to prune unregistered apns token", "error", rmErr)
		}
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		m.logger.Warn("apns gateway returned non-2xx", "status", resp.StatusCode, "pane_id", event.PaneID)
	}
}

func buildAPNSAlertCopy(event APNSTransitionEvent, showSessionName bool) (title, body string) {
	if strings.TrimSpace(event.Title) != "" {
		title, body = strings.TrimSpace(event.Title), strings.TrimSpace(event.Body)
		if !showSessionName && strings.TrimSpace(event.SessionName) != "" {
			title = strings.ReplaceAll(title, strings.TrimSpace(event.SessionName), "A session")
		}
		if host := strings.TrimSpace(event.Hostname); host != "" && body != "" {
			body = strings.TrimSuffix(body, ".") + " on " + host + "."
		}
		return title, body
	}
	label := "A session"
	if showSessionName && strings.TrimSpace(event.SessionName) != "" {
		label = strings.TrimSpace(event.SessionName)
	}
	hostSuffix := ""
	if host := strings.TrimSpace(event.Hostname); host != "" {
		hostSuffix = " on " + host
	}
	switch event.Kind {
	case "question":
		return label + " has a question", "Tap to answer" + hostSuffix + "."
	case "finished":
		return label + " finished", "Tap to read the reply" + hostSuffix + "."
	default:
		return label + " needs approval", "Tap to review and approve" + hostSuffix + "."
	}
}

func validateAPNSRegistration(reg APNSRegistration) error {
	if len(reg.Token) < 32 || len(reg.Token) > 256 {
		return errors.New("invalid apns token length")
	}
	if _, err := hex.DecodeString(reg.Token); err != nil {
		return errors.New("apns token must be hex")
	}
	if reg.Environment != "production" && reg.Environment != "sandbox" {
		return errors.New("apns environment must be production or sandbox")
	}
	return nil
}

func (m *APNSManager) load() error {
	data, err := os.ReadFile(m.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read apns tokens: %w", err)
	}
	var file apnsStoreFile
	if err := json.Unmarshal(data, &file); err != nil {
		return fmt.Errorf("parse apns tokens: %w", err)
	}
	m.registrations = file.Registrations
	return nil
}

func (m *APNSManager) saveLocked() error {
	raw, err := json.MarshalIndent(apnsStoreFile{Registrations: m.registrations}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode apns tokens: %w", err)
	}
	return atomicWrite(m.path, raw, 0o600)
}
