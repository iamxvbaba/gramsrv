package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"telesrv/internal/config"
	"telesrv/internal/store"
	"telesrv/internal/store/postgres"
)

// Configuration Center admin API (see docs/configuration-center.md).
//
// Phase B exposes the non-secret configuration surface: reading the effective
// configuration, staging and applying revisions, rolling back, history and the
// feature catalog. Secret values are never read here (Phase D adds the Vault
// write path); every secret is redacted on every output path (CFG-029/CFG-033).

var errConfigUnavailable = errors.New("configuration store is not available (no database)")

// clampQueryInt parses an optional integer query parameter, clamped to
// [min,max] (or the default when absent/unparsable).
func clampQueryInt(raw string, def, min, max int) int {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		v = def
	}
	if v < min {
		v = min
	}
	if v > max {
		v = max
	}
	return v
}

// configStore lazily builds the persistence layer from the read pool. It returns
// nil when the process has no database (a configuration-free test or a
// deployment without Postgres).
func (s *server) configStore() store.ServerConfigStore {
	if s.cfgStore == nil {
		s.cfgOnce.Do(func() {
			if s.read != nil && s.read.pool != nil {
				s.cfgStore = postgres.NewServerConfigStore(s.read.pool, config.FeatureFor)
			}
		})
	}
	return s.cfgStore
}

func (s *server) requireConfigStore(w http.ResponseWriter) store.ServerConfigStore {
	st := s.configStore()
	if st == nil {
		writeAPIError(w, http.StatusServiceUnavailable, errConfigUnavailable.Error())
		return nil
	}
	return st
}

// effectiveOverrides returns the live override map and its version.
func (s *server) effectiveOverrides(ctx context.Context, st store.ServerConfigStore) (map[string]string, int64, error) {
	rows, err := st.ListServerConfig(ctx)
	if err != nil {
		return nil, 0, err
	}
	version, err := st.CurrentVersion(ctx)
	if err != nil {
		return nil, 0, err
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.Key] = r.Value
	}
	return out, version, nil
}

type configFieldJSON struct {
	Key         string   `json:"key"`
	Group       string   `json:"group"`
	Feature     string   `json:"feature"`
	Type        string   `json:"type"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Secret      bool     `json:"secret"`
	Reload      string   `json:"reload"`
	Bootstrap   bool     `json:"bootstrap"`
	Default     string   `json:"default"`
	Value       string   `json:"value"`
	Configured  bool     `json:"configured"`
	Source      string   `json:"source"`
	Changed     bool     `json:"changed"`
	Enum        []string `json:"enum,omitempty"`
}

// buildConfigField renders one registry key with its effective value. A secret
// never carries a value (CFG-004/CFG-034).
func buildConfigField(spec config.Spec, override string, hasOverride bool) configFieldJSON {
	def := config.FormatDefault(spec)
	f := configFieldJSON{
		Key: spec.Key, Group: spec.Group, Feature: spec.Feature, Type: spec.Type.String(),
		Label: spec.Label, Description: spec.Description, Secret: spec.Secret,
		Reload: spec.Reload.String(), Bootstrap: spec.Bootstrap, Default: def, Enum: spec.Enum,
	}
	if spec.Secret {
		// Configured/version metadata arrives with the Vault phase; never a value.
		f.Source = "vault"
		return f
	}
	// The process environment outranks an override, so surface it: an operator
	// who saves a value must not be told it is applied while an environment
	// variable silently wins (the loader uses the same precedence).
	if envVal, ok := os.LookupEnv(spec.Key); ok && strings.TrimSpace(envVal) != "" {
		f.Value = envVal
		f.Source = "environment"
		f.Configured = true
		f.Changed = envVal != def
		return f
	}
	switch {
	case hasOverride:
		f.Value = override
		f.Source = "ui"
		f.Configured = true
		f.Changed = override != def
	default:
		f.Value = def
		f.Source = "default"
	}
	f.Configured = hasOverride
	return f
}

func (s *server) handleServerConfigAPI(w http.ResponseWriter, r *http.Request) {
	st := s.requireConfigStore(w)
	if st == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	overrides, version, err := s.effectiveOverrides(ctx, st)
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	fields := make([]configFieldJSON, 0, 512)
	for _, spec := range config.Registry() {
		ov, has := overrides[spec.Key]
		fields = append(fields, buildConfigField(spec, ov, has))
	}
	writeJSON(w, http.StatusOK, map[string]any{"version": version, "fields": fields})
}

func (s *server) handleServerConfigExportAPI(w http.ResponseWriter, r *http.Request) {
	st := s.requireConfigStore(w)
	if st == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	overrides, version, err := s.effectiveOverrides(ctx, st)
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	values := make(map[string]string, 512)
	for _, spec := range config.Registry() {
		if spec.Secret {
			values[spec.Key] = "[REDACTED]" // CFG-033
			continue
		}
		if envVal, ok := os.LookupEnv(spec.Key); ok && strings.TrimSpace(envVal) != "" {
			values[spec.Key] = envVal
			continue
		}
		if ov, ok := overrides[spec.Key]; ok {
			values[spec.Key] = ov
			continue
		}
		values[spec.Key] = config.FormatDefault(spec)
	}
	writeJSON(w, http.StatusOK, map[string]any{"version": version, "values": values})
}

// --- change planning ------------------------------------------------------

type configPatchRequest struct {
	ExpectedVersion int64              `json:"expected_version"`
	Changes         map[string]*string `json:"changes"`
}

type configChangePlan struct {
	Key             string `json:"key"`
	Action          string `json:"action"` // set | delete
	Feature         string `json:"feature"`
	Reload          string `json:"reload"`
	RestartRequired bool   `json:"restart_required"`
	Value           string `json:"value,omitempty"`
}

// planConfigChanges validates a requested change set without writing anything
// (CFG-018). Secret and bootstrap keys are refused here; they are not editable
// through this surface.
func planConfigChanges(changes map[string]*string) ([]configChangePlan, error) {
	if len(changes) == 0 {
		return nil, errors.New("no changes were provided")
	}
	keys := make([]string, 0, len(changes))
	for k := range changes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	plan := make([]configChangePlan, 0, len(keys))
	for _, key := range keys {
		spec, ok := config.Lookup(key)
		if !ok {
			return nil, errors.New("unknown configuration key " + key)
		}
		if spec.Bootstrap {
			return nil, errors.New(key + " is bootstrap-only and cannot be edited in the UI")
		}
		if spec.Secret {
			return nil, errors.New(key + " is a secret; use the secrets surface")
		}
		entry := configChangePlan{
			Key: key, Feature: spec.Feature, Reload: spec.Reload.String(),
			RestartRequired: spec.Reload == config.ReloadRestart,
		}
		raw := changes[key]
		if raw == nil {
			entry.Action = string(store.ConfigChangeDelete)
		} else {
			normalized, err := validateConfigValue(spec, *raw)
			if err != nil {
				return nil, err
			}
			entry.Action = string(store.ConfigChangeSet)
			entry.Value = normalized
		}
		plan = append(plan, entry)
	}
	return plan, nil
}

// validateConfigValue parses raw against the Spec type and runs its validator.
func validateConfigValue(spec config.Spec, raw string) (string, error) {
	parsed, err := config.ParseValue(spec, raw)
	if err != nil {
		return "", err
	}
	if spec.Type == config.TypeEnum && len(spec.Enum) > 0 {
		ok := false
		for _, allowed := range spec.Enum {
			if strings.EqualFold(strings.TrimSpace(raw), allowed) {
				ok = true
				break
			}
		}
		if !ok {
			return "", errors.New(spec.Key + " must be one of " + strings.Join(spec.Enum, ", "))
		}
	}
	if spec.Required && strings.TrimSpace(raw) == "" {
		return "", errors.New(spec.Key + " is required")
	}
	if spec.Validate != nil {
		if err := spec.Validate(parsed); err != nil {
			return "", err
		}
	}
	return config.ValueToString(spec, parsed), nil
}

func planToInputs(plan []configChangePlan) []store.ConfigChangeInput {
	inputs := make([]store.ConfigChangeInput, 0, len(plan))
	for _, p := range plan {
		inputs = append(inputs, store.ConfigChangeInput{
			Key: p.Key, Value: p.Value, Action: store.ConfigChangeAction(p.Action), FeatureID: p.Feature,
		})
	}
	return inputs
}

func planDetails(plan []configChangePlan) map[string]any {
	restart := false
	for _, p := range plan {
		if p.RestartRequired {
			restart = true
		}
	}
	return map[string]any{"affected": plan, "restart_required": restart}
}

func (s *server) handlePatchServerConfigAPI(w http.ResponseWriter, r *http.Request) {
	var body configPatchRequest
	if !decodeAction(w, r, &body) {
		return
	}
	plan, err := planConfigChanges(body.Changes)
	if err != nil {
		writeAPIError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := s.validateCandidate(ctx, plan); err != nil {
		writeAPIError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dry_run": true, "expected_version": body.ExpectedVersion,
		"affected": plan, "restart_required": anyRestart(plan),
	})
}

// validateCandidate validates the complete candidate before it is persisted
// (spec 4.4): the whole-config loader runs with the proposed overrides applied
// (cross-cutting rules such as serverless-without-listener are enforced), and
// enabling a feature with unmet Requires or missing required secrets is refused
// (CFG-046/047) — server-side, so the API cannot bypass the UI gate.
func (s *server) validateCandidate(ctx context.Context, plan []configChangePlan) error {
	st := s.configStore()
	base := map[string]string{}
	if st != nil {
		overrides, _, err := s.effectiveOverrides(ctx, st)
		if err == nil {
			base = overrides
		}
	}
	proposed := make(map[string]string, len(base))
	for k, v := range base {
		proposed[k] = v
	}
	for _, p := range plan {
		if p.Action == string(store.ConfigChangeDelete) {
			delete(proposed, p.Key)
		} else {
			proposed[p.Key] = p.Value
		}
	}
	if err := config.ValidateOverrides(proposed); err != nil {
		return err
	}
	return s.validateEnablement(ctx, base, proposed)
}

func (s *server) validateEnablement(ctx context.Context, base, proposed map[string]string) error {
	byID := map[string]config.FeatureSpec{}
	for _, f := range config.FeatureCatalog() {
		byID[f.ID] = f
	}
	enabled := func(f config.FeatureSpec, m map[string]string) bool {
		if f.EnabledKey == "" {
			return true
		}
		spec, ok := config.Lookup(f.EnabledKey)
		if !ok {
			return true
		}
		raw, present := m[f.EnabledKey]
		if !present {
			b, _ := spec.Default.(bool)
			return b
		}
		parsed, err := config.ParseValue(spec, raw)
		if err != nil {
			return false
		}
		b, _ := parsed.(bool)
		return b
	}
	for _, f := range config.FeatureCatalog() {
		if f.EnabledKey == "" {
			continue
		}
		// Only a feature being turned ON by this candidate is gated; an
		// already-enabled feature is not re-litigated by an unrelated change.
		if !enabled(f, proposed) || enabled(f, base) {
			continue
		}
		for _, dep := range f.Requires {
			d, ok := byID[dep]
			if ok && !enabled(d, proposed) {
				return fmt.Errorf("cannot enable %s: it requires %s, which is not enabled", f.ID, dep)
			}
		}
		if len(f.Secrets) > 0 && !s.secretsConfigured(ctx, f.Secrets) {
			return fmt.Errorf("cannot enable %s: its %d required secret(s) are not configured (Vault is unavailable or empty); configure them first", f.ID, len(f.Secrets))
		}
	}
	return nil
}

// secretsConfigured reports whether every named secret is present in Vault.
func (s *server) secretsConfigured(ctx context.Context, keys []string) bool {
	store := s.secretStore()
	if store == nil || !store.Available() {
		return false
	}
	data, _, err := store.Read(ctx)
	if err != nil {
		return false
	}
	for _, key := range keys {
		if _, ok := data[key]; !ok {
			return false
		}
	}
	return true
}

func anyRestart(plan []configChangePlan) bool {
	for _, p := range plan {
		if p.RestartRequired {
			return true
		}
	}
	return false
}

// --- apply / rollback -----------------------------------------------------

type applyServerConfigRequest struct {
	CommandID       string             `json:"command_id"`
	Reason          string             `json:"reason"`
	Confirm         bool               `json:"confirm"`
	ExpectedVersion int64              `json:"expected_version"`
	Changes         map[string]*string `json:"changes"`
}

func (s *server) handleApplyServerConfigAPI(w http.ResponseWriter, r *http.Request) {
	var body applyServerConfigRequest
	if !decodeAction(w, r, &body) {
		return
	}
	meta := s.commandMetaFromAPI(r, body.CommandID, body.Reason, body.Confirm, "apply-server-config")
	plan, err := planConfigChanges(body.Changes)
	if err != nil {
		writeAPIError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	details := planDetails(plan)
	{
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		err := s.validateCandidate(ctx, plan)
		cancel()
		if err != nil {
			writeAPIError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
	}
	if meta.DryRun {
		writeJSON(w, http.StatusOK, serverCommandResult(meta, "server.apply_config", nil, "configuration validated (dry run)", details))
		return
	}
	st := s.requireConfigStore(w)
	if st == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	version, err := st.ApplyRevision(ctx, body.ExpectedVersion, meta.Actor, meta.Reason, planToInputs(plan))
	if errors.Is(err, store.ErrConfigVersionConflict) {
		writeAPIError(w, http.StatusConflict, "configuration changed since it was loaded; reload and retry")
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, serverCommandResult(meta, "server.apply_config", err, "configuration apply failed", details))
		return
	}
	details["version"] = version
	writeJSON(w, http.StatusOK, serverCommandResult(meta, "server.apply_config", nil, "configuration applied", details))
}

type rollbackServerConfigRequest struct {
	CommandID       string `json:"command_id"`
	Reason          string `json:"reason"`
	Confirm         bool   `json:"confirm"`
	ExpectedVersion int64  `json:"expected_version"`
	TargetVersion   int64  `json:"target_version"`
}

func (s *server) handleRollbackServerConfigAPI(w http.ResponseWriter, r *http.Request) {
	var body rollbackServerConfigRequest
	if !decodeAction(w, r, &body) {
		return
	}
	meta := s.commandMetaFromAPI(r, body.CommandID, body.Reason, body.Confirm, "rollback-server-config")
	if body.TargetVersion <= 0 {
		writeAPIError(w, http.StatusBadRequest, "target_version is required")
		return
	}
	details := map[string]any{"target_version": body.TargetVersion}
	if meta.DryRun {
		writeJSON(w, http.StatusOK, serverCommandResult(meta, "server.rollback_config", nil, "rollback validated (dry run)", details))
		return
	}
	st := s.requireConfigStore(w)
	if st == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	version, err := st.RollbackTo(ctx, body.ExpectedVersion, body.TargetVersion, meta.Actor, meta.Reason)
	switch {
	case errors.Is(err, store.ErrConfigVersionConflict):
		writeAPIError(w, http.StatusConflict, "configuration changed since it was loaded; reload and retry")
		return
	case errors.Is(err, store.ErrConfigRevisionNotFound):
		writeAPIError(w, http.StatusNotFound, "target revision not found")
		return
	case err != nil:
		writeJSON(w, http.StatusBadGateway, serverCommandResult(meta, "server.rollback_config", err, "rollback failed", details))
		return
	}
	details["version"] = version
	writeJSON(w, http.StatusOK, serverCommandResult(meta, "server.rollback_config", nil, "rollback applied as a new revision", details))
}

// --- history --------------------------------------------------------------

type configChangeJSON struct {
	Key     string `json:"key"`
	Feature string `json:"feature"`
	Action  string `json:"action"`
	OldHash string `json:"old_hash,omitempty"`
	NewHash string `json:"new_hash,omitempty"`
	Reload  string `json:"reload"`
	Secret  bool   `json:"secret"`
	Restart bool   `json:"restart_required"`
}

func buildChangeJSON(ch store.ConfigChange) configChangeJSON {
	out := configChangeJSON{Key: ch.ConfigKey, Feature: ch.FeatureID, Action: ch.Action, OldHash: ch.OldHash, NewHash: ch.NewHash}
	if spec, ok := config.Lookup(ch.ConfigKey); ok {
		out.Reload = spec.Reload.String()
		out.Secret = spec.Secret
		out.Restart = spec.Reload == config.ReloadRestart
	}
	// A secret change shows only *** plus the Vault version (Phase D); the hash
	// is not a value and is safe to omit for secrets.
	if out.Secret {
		out.OldHash, out.NewHash = "", ""
	}
	return out
}

func (s *server) handleServerConfigHistoryAPI(w http.ResponseWriter, r *http.Request) {
	st := s.requireConfigStore(w)
	if st == nil {
		return
	}
	limit := clampQueryInt(r.URL.Query().Get("limit"), 50, 1, 200)
	offset := clampQueryInt(r.URL.Query().Get("offset"), 0, 0, 1<<30)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	revisions, hasMore, err := st.ListRevisions(ctx, limit, offset)
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	type revisionJSON struct {
		Version   int64              `json:"version"`
		Actor     string             `json:"actor"`
		Reason    string             `json:"reason"`
		CreatedAt time.Time          `json:"created_at"`
		AppliedAt time.Time          `json:"applied_at,omitzero"`
		Changes   []configChangeJSON `json:"changes"`
	}
	out := make([]revisionJSON, 0, len(revisions))
	for _, rev := range revisions {
		changes, err := st.ListChanges(ctx, rev.Version)
		if err != nil {
			writeAPIError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		item := revisionJSON{Version: rev.Version, Actor: rev.Actor, Reason: rev.Reason, CreatedAt: rev.CreatedAt, AppliedAt: rev.AppliedAt, Changes: make([]configChangeJSON, 0, len(changes))}
		for _, ch := range changes {
			item.Changes = append(item.Changes, buildChangeJSON(ch))
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"revisions": out, "has_more": hasMore})
}

// --- features -------------------------------------------------------------

type featureJSON struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Category       string   `json:"category"`
	Owner          string   `json:"owner"`
	Docs           string   `json:"docs,omitempty"`
	EnabledKey     string   `json:"enabled_key,omitempty"`
	AlwaysOn       bool     `json:"always_on"`
	Enabled        bool     `json:"enabled"`
	DisableMode    string   `json:"disable_mode"`
	Danger         string   `json:"danger"`
	Requires       []string `json:"requires,omitempty"`
	Conflicts      []string `json:"conflicts,omitempty"`
	Status         string   `json:"status"`
	RestartPending bool     `json:"restart_pending"`
	KeyCount       int      `json:"key_count"`
	ChangedCount   int      `json:"changed_count"`
	SecretCount    int      `json:"secret_count"`
	Keys           []string `json:"keys"`
}

func (s *server) buildFeatureJSON(fs config.FeatureSpec, overrides map[string]string, restartPending map[string]bool) featureJSON {
	out := featureJSON{
		ID: fs.ID, Title: fs.Title, Description: fs.Description, Category: fs.Category, Owner: fs.Owner,
		Docs: fs.Docs, EnabledKey: fs.EnabledKey, DisableMode: fs.DisableMode.String(), Danger: fs.Danger.String(),
		Requires: fs.Requires, Conflicts: fs.Conflicts, Keys: fs.Keys,
		KeyCount: len(fs.Keys), SecretCount: len(fs.Secrets),
	}
	for _, key := range fs.Keys {
		if _, ok := overrides[key]; ok {
			out.ChangedCount++
		}
	}
	if fs.EnabledKey == "" {
		out.AlwaysOn = true
		out.Enabled = true
	} else if spec, ok := config.Lookup(fs.EnabledKey); ok {
		if ov, present := overrides[fs.EnabledKey]; present {
			parsed, err := config.ParseValue(spec, ov)
			if err == nil {
				out.Enabled, _ = parsed.(bool)
			}
		} else {
			out.Enabled, _ = spec.Default.(bool)
		}
	}
	out.RestartPending = restartPending[fs.ID]
	switch {
	case !out.Enabled && !out.AlwaysOn:
		out.Status = "disabled"
	case out.RestartPending:
		out.Status = "restart_pending"
	default:
		out.Status = "enabled"
	}
	return out
}

// restartPendingByFeature reports features whose latest Restart-class change is
// newer than the last recorded restart (spec 512). A Hot change to another
// feature no longer clears the badge, and the badge clears only when a process
// start records the applied version (see cmd/telesrv's reloader).
func (s *server) restartPendingByFeature(ctx context.Context, st store.ServerConfigStore) (map[string]bool, error) {
	out := map[string]bool{}
	ack, err := st.LatestRestartAck(ctx)
	if err != nil {
		return nil, err
	}
	revisions, _, err := st.ListRevisions(ctx, 200, 0)
	if err != nil {
		return nil, err
	}
	for _, rev := range revisions {
		if rev.Version <= ack {
			break
		}
		changes, err := st.ListChanges(ctx, rev.Version)
		if err != nil {
			return nil, err
		}
		for _, ch := range changes {
			if spec, ok := config.Lookup(ch.ConfigKey); ok && spec.Reload == config.ReloadRestart {
				out[ch.FeatureID] = true
			}
		}
	}
	return out, nil
}

func (s *server) handleServerFeaturesAPI(w http.ResponseWriter, r *http.Request) {
	st := s.requireConfigStore(w)
	if st == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	overrides, _, err := s.effectiveOverrides(ctx, st)
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	pending, err := s.restartPendingByFeature(ctx, st)
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	features := config.FeatureCatalog()
	out := make([]featureJSON, 0, len(features))
	for _, f := range features {
		out = append(out, s.buildFeatureJSON(f, overrides, pending))
	}
	writeJSON(w, http.StatusOK, map[string]any{"features": out})
}

func (s *server) handleServerFeatureAPI(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	fs, ok := config.Feature(id)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "unknown feature "+id)
		return
	}
	st := s.requireConfigStore(w)
	if st == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	overrides, _, err := s.effectiveOverrides(ctx, st)
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	pending, err := s.restartPendingByFeature(ctx, st)
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	fields := make([]configFieldJSON, 0, len(fs.Keys))
	for _, key := range fs.Keys {
		spec, _ := config.Lookup(key)
		ov, has := overrides[key]
		fields = append(fields, buildConfigField(spec, ov, has))
	}
	secrets, _ := s.secretMetadataList(ctx, fs.Secrets)
	history, err := st.ListRevisionsForFeature(ctx, id, 50)
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if history == nil {
		history = []int64{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"feature": s.buildFeatureJSON(fs, overrides, pending),
		"fields":  fields,
		"secrets": secrets,
		"history": history,
	})
}

// --- setup checks ---------------------------------------------------------

type testFeatureRequest struct {
	Feature string `json:"feature"`
}

func (s *server) handleTestFeatureAPI(w http.ResponseWriter, r *http.Request) {
	var body testFeatureRequest
	if !decodeAction(w, r, &body) {
		return
	}
	fs, ok := config.Feature(strings.TrimSpace(body.Feature))
	if !ok {
		writeAPIError(w, http.StatusNotFound, "unknown feature "+body.Feature)
		return
	}
	// Phase B: no feature declares a SetupCheck yet, so the result is a
	// deterministic "healthy / no check". The bounded, SSRF-safe checks land
	// with the feature catalogue work (CFG-050).
	status := "healthy"
	detail := "no setup check is configured for this feature"
	if fs.SetupCheck != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		// Pass the effective configuration (env + persisted overrides) so a check
		// agrees with what the running process actually uses.
		cfgArg, ok := s.effectiveAppConfig(ctx)
		if !ok {
			cfgArg = config.Config{}
		}
		if err := fs.SetupCheck(ctx, cfgArg); err != nil {
			status = "error"
			detail = err.Error()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"feature": fs.ID, "status": status, "detail": detail})
}

// effectiveAppConfig loads the configuration the running process uses: the
// process environment plus the persisted non-secret overrides. It returns
// ok=false when the loader fails.
func (s *server) effectiveAppConfig(ctx context.Context) (config.Config, bool) {
	if st := s.configStore(); st != nil {
		if overrides, _, err := s.effectiveOverrides(ctx, st); err == nil {
			if loaded, err := config.LoadWithOverrides(overrides); err == nil {
				return loaded, true
			}
		}
	}
	if loaded, err := config.Load(); err == nil {
		return loaded, true
	}
	return config.Config{}, false
}
