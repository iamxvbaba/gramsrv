package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"telesrv/internal/config"
	"telesrv/internal/store"
	"telesrv/internal/vault"
)

// secretRateKey keys the secret limiter by operator and client IP, so both a
// single account and a single source are bounded (CFG-036).
func secretRateKey(r *http.Request, actor string) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return actor + "|" + host
}

// Configuration Center secret operations (docs/configuration-center.md sections
// 6.3 and 7). Secrets are written to Vault KV v2 and are never returned by any
// path (CFG-021/CFG-029/CFG-034). A write requires step-up re-authentication
// (CFG-022/CFG-023) and a check-and-set on the version the operator saw
// (CFG-024). Every write is audited in config_changes with the key and Vault
// version only (CFG-031).

// fixedWindowLimiter is a tiny per-key limiter for secret endpoints (CFG-036).
type fixedWindowLimiter struct {
	mu        sync.Mutex
	window    time.Duration
	limit     int
	hits      map[string][]time.Time
	nextSweep time.Time
}

func newFixedWindowLimiter(limit int, window time.Duration) *fixedWindowLimiter {
	return &fixedWindowLimiter{window: window, limit: limit, hits: map[string][]time.Time{}}
}

func (l *fixedWindowLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-l.window)
	// Periodically drop keys whose window has fully expired; otherwise a
	// stream of distinct client IPs behind a trusted proxy would grow hits
	// without bound.
	if l.nextSweep.IsZero() || !now.Before(l.nextSweep) {
		for existing, times := range l.hits {
			kept := times[:0]
			for _, at := range times {
				if at.After(cutoff) {
					kept = append(kept, at)
				}
			}
			if len(kept) == 0 {
				delete(l.hits, existing)
			} else {
				l.hits[existing] = kept
			}
		}
		l.nextSweep = now.Add(l.window)
	}
	kept := l.hits[key][:0]
	for _, at := range l.hits[key] {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	if len(kept) >= l.limit {
		l.hits[key] = kept
		return false
	}
	l.hits[key] = append(kept, now)
	return true
}

// secretStore lazily builds the Vault client from the bootstrap environment. A
// deployment without TELESRV_VAULT_ADDR gets a client whose Available() is
// false, so development mode keeps working.
func (s *server) secretStore() vault.SecretStore {
	s.vaultOnce.Do(func() {
		cfg := vault.Config{
			Addr:       s.cfg.VaultAddr,
			Namespace:  s.cfg.VaultNamespace,
			CACertPath: s.cfg.VaultCACert,
			AuthMount:  s.cfg.VaultAuthMount,
			Role:       s.cfg.VaultRole,
			Token:      s.cfg.VaultToken,
			TokenFile:  s.cfg.VaultTokenFile,
			SecretPath: s.cfg.VaultSecretPath,
		}
		client, err := vault.New(context.Background(), cfg)
		if err != nil {
			// A broken bootstrap does not crash the panel: the secret surface
			// simply reports Vault as unavailable.
			s.vaultErr = err.Error()
			s.vaultStore = &vault.Client{}
			return
		}
		s.vaultStore = client
	})
	return s.vaultStore
}

// vaultHint explains, without secrets, why the secret store is unavailable.
func (s *server) vaultHint() string {
	if s.cfg.VaultAddr == "" {
		return "TELESRV_VAULT_ADDR is not configured for the admin panel"
	}
	if s.vaultErr != "" {
		return "Vault bootstrap failed: " + s.vaultErr
	}
	if s.cfg.VaultToken == "" && s.cfg.VaultTokenFile == "" && s.cfg.VaultRole == "" {
		return "no Vault credential: set TELESRV_VAULT_TOKEN, TELESRV_VAULT_TOKEN_FILE or TELESRV_VAULT_ROLE"
	}
	return "Vault is configured but not reachable"
}

// secretMetadataList returns per-key metadata (configured/version/rotation) for
// the given secret keys. Values are never included. vaultAvailable reports
// whether the deployment has a usable Vault.
func (s *server) secretMetadataList(ctx context.Context, keys []string) ([]map[string]any, bool) {
	store := s.secretStore()
	available := store != nil && store.Available()
	data := map[string]string{}
	var version int64
	var rotated time.Time
	if available {
		if d, v, err := store.Read(ctx); err == nil {
			data, version = d, v
		}
		if v, created, err := store.Metadata(ctx); err == nil {
			if v > version {
				version = v
			}
			rotated = created
		}
	}
	out := make([]map[string]any, 0, len(keys))
	for _, key := range keys {
		spec, _ := config.Lookup(key)
		_, present := data[key]
		entry := map[string]any{
			"key": key, "feature": spec.Feature, "configured": present,
			"vault_available": available, "version": version,
		}
		if present && !rotated.IsZero() {
			entry["rotated_at"] = rotated
		} else {
			entry["rotated_at"] = nil
		}
		out = append(out, entry)
	}
	return out, available
}

func (s *server) handleServerSecretsAPI(w http.ResponseWriter, r *http.Request) {
	keys := make([]string, 0, 32)
	for _, spec := range config.Registry() {
		if spec.Secret {
			keys = append(keys, spec.Key)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	secrets, available := s.secretMetadataList(ctx, keys)
	resp := map[string]any{"secrets": secrets, "vault_available": available}
	if !available {
		resp["vault_hint"] = s.vaultHint()
	}
	writeJSON(w, http.StatusOK, resp)
}

// stepUp verifies the current operator's login credential again (CFG-022). It
// reuses the same credential check as login (CFG-023); no second credential
// store exists.
func (s *server) stepUp(r *http.Request, password string) bool {
	actor := actorFromContext(r.Context())
	if actor == "" {
		return false
	}
	_, ok := s.authenticateLogin(r.Context(), loginRequest{Username: actor, Secret: password})
	return ok
}

func (s *server) secretLimiter() *fixedWindowLimiter {
	return s.secretLimit
}

type writeSecretRequest struct {
	CommandID       string `json:"command_id"`
	Reason          string `json:"reason"`
	Confirm         bool   `json:"confirm"`
	Key             string `json:"key"`
	Value           string `json:"value"`
	ExpectedVersion int64  `json:"expected_version"`
	Password        string `json:"password"`
}

type rotateSecretRequest struct {
	CommandID       string `json:"command_id"`
	Reason          string `json:"reason"`
	Confirm         bool   `json:"confirm"`
	Key             string `json:"key"`
	ExpectedVersion int64  `json:"expected_version"`
	Password        string `json:"password"`
}

type deleteSecretRequest struct {
	CommandID       string `json:"command_id"`
	Reason          string `json:"reason"`
	Confirm         bool   `json:"confirm"`
	Key             string `json:"key"`
	ConfirmKey      string `json:"confirm_key"`
	ExpectedVersion int64  `json:"expected_version"`
	Password        string `json:"password"`
}

func (s *server) handleWriteServerSecretAPI(w http.ResponseWriter, r *http.Request) {
	var body writeSecretRequest
	if !decodeAction(w, r, &body) {
		return
	}
	s.applySecretWrite(w, r, body.CommandID, body.Reason, body.Confirm, body.Key, body.Value, body.ExpectedVersion, body.Password, false)
}

func (s *server) handleRotateServerSecretAPI(w http.ResponseWriter, r *http.Request) {
	var body rotateSecretRequest
	if !decodeAction(w, r, &body) {
		return
	}
	s.applySecretWrite(w, r, body.CommandID, body.Reason, body.Confirm, body.Key, "", body.ExpectedVersion, body.Password, true)
}

func (s *server) handleDeleteServerSecretAPI(w http.ResponseWriter, r *http.Request) {
	var body deleteSecretRequest
	if !decodeAction(w, r, &body) {
		return
	}
	meta := s.commandMetaFromAPI(r, body.CommandID, body.Reason, body.Confirm, "delete-server-secret")
	spec, ok := config.Lookup(body.Key)
	if !ok || !spec.Secret {
		writeAPIError(w, http.StatusUnprocessableEntity, "unknown secret key "+body.Key)
		return
	}
	if body.ConfirmKey != body.Key {
		writeAPIError(w, http.StatusUnprocessableEntity, "type the secret key exactly to confirm deletion")
		return
	}
	if meta.DryRun {
		writeJSON(w, http.StatusOK, serverCommandResult(meta, "server.delete_secret", nil, "secret deletion validated (dry run)",
			map[string]any{"key": body.Key, "reload_classes": []string{spec.Reload.String()}}))
		return
	}
	if !s.secretLimiter().allow(secretRateKey(r, meta.Actor)) {
		writeAPIError(w, http.StatusTooManyRequests, "too many secret operations; try again shortly")
		return
	}
	if !s.stepUp(r, body.Password) {
		writeAPIError(w, http.StatusUnauthorized, "re-authentication required to delete a secret")
		return
	}
	store := s.secretStore()
	if store == nil || !store.Available() {
		writeAPIError(w, http.StatusServiceUnavailable, vault.ErrUnavailable.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	data, version, err := store.Read(ctx)
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, "vault read failed")
		return
	}
	if body.ExpectedVersion != version {
		writeAPIError(w, http.StatusConflict, "the secret changed since it was loaded; reload and retry")
		return
	}
	delete(data, body.Key)
	newVersion, err := store.Write(ctx, data, version)
	if errors.Is(err, vault.ErrVersionConflict) {
		writeAPIError(w, http.StatusConflict, "the secret changed since it was loaded; reload and retry")
		return
	}
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, "vault write failed")
		return
	}
	s.recordSecretChange(ctx, meta.Actor, meta.Reason, spec, "secret_delete", newVersion)
	writeJSON(w, http.StatusOK, serverCommandResult(meta, "server.delete_secret", nil, "secret deleted",
		secretResponse(body.Key, newVersion, spec.Reload.String())))
}

// applySecretWrite handles both write and rotate. rotate generates a fresh
// random value (CFG-024/rotation).
func (s *server) applySecretWrite(w http.ResponseWriter, r *http.Request, commandID, reason string, confirm bool, key, value string, expectedVersion int64, password string, rotate bool) {
	meta := s.commandMetaFromAPI(r, commandID, reason, confirm, "write-server-secret")
	spec, ok := config.Lookup(key)
	if !ok || !spec.Secret {
		writeAPIError(w, http.StatusUnprocessableEntity, "unknown secret key "+key)
		return
	}
	reloadClasses := []string{spec.Reload.String()}
	if meta.DryRun {
		writeJSON(w, http.StatusOK, serverCommandResult(meta, "server.write_secret", nil, "secret write validated (dry run)",
			map[string]any{"key": key, "reload_classes": reloadClasses}))
		return
	}
	// The rate-limit slot is taken before verifying the password, so a wrong
	// password cannot be brute-forced through this endpoint (CFG-036).
	if !s.secretLimiter().allow(secretRateKey(r, meta.Actor)) {
		writeAPIError(w, http.StatusTooManyRequests, "too many secret operations; try again shortly")
		return
	}
	if !s.stepUp(r, password) {
		writeAPIError(w, http.StatusUnauthorized, "re-authentication required to write a secret")
		return
	}
	if rotate {
		value = randomSecretValue()
	}
	if value == "" {
		writeAPIError(w, http.StatusUnprocessableEntity, "secret value must not be empty")
		return
	}
	store := s.secretStore()
	if store == nil || !store.Available() {
		writeAPIError(w, http.StatusServiceUnavailable, vault.ErrUnavailable.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	data, version, err := store.Read(ctx)
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, "vault read failed")
		return
	}
	if expectedVersion != version {
		writeAPIError(w, http.StatusConflict, "the secret changed since it was loaded; reload and retry")
		return
	}
	data[key] = value
	newVersion, err := store.Write(ctx, data, version)
	if errors.Is(err, vault.ErrVersionConflict) {
		writeAPIError(w, http.StatusConflict, "the secret changed since it was loaded; reload and retry")
		return
	}
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, "vault write failed")
		return
	}
	s.recordSecretChange(ctx, meta.Actor, meta.Reason, spec, "secret_set", newVersion)
	message := "secret written"
	if rotate {
		message = "secret rotated"
	}
	writeJSON(w, http.StatusOK, serverCommandResult(meta, "server.write_secret", nil, message,
		secretResponse(key, newVersion, spec.Reload.String())))
}

// recordSecretChange writes the audit row (key + Vault version only). A failure
// is not surfaced to the caller: the secret is already persisted, and the next
// reconciliation can note the gap -- failing the request would only confuse the
// operator about whether the secret was stored.
func (s *server) recordSecretChange(ctx context.Context, actor, reason string, spec config.Spec, action string, vaultVersion int64) {
	cs := s.configStore()
	if cs == nil {
		return
	}
	_, _ = cs.RecordSecretChange(ctx, actor, reason, []store.SecretChange{{
		Key: spec.Key, FeatureID: spec.Feature, Action: action, VaultVersion: vaultVersion,
	}})
}

// secretResponse contains only the fields CFG-021 allows: key, version,
// created_at and reload_classes. It never echoes the value.
func secretResponse(key string, version int64, reload string) map[string]any {
	return map[string]any{
		"key":            key,
		"version":        version,
		"created_at":     time.Now().UTC(),
		"reload_classes": []string{reload},
	}
}

// randomSecretValue returns a 32-byte hex secret.
func randomSecretValue() string {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(buf[:])
}
