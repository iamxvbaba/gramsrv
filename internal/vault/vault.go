// Package vault is the Configuration Center's HashiCorp Vault integration
// (docs/configuration-center.md section 7). It speaks the KV v2 HTTP API
// directly: telesrv holds a narrowly scoped token and performs write-only
// secret operations, so pulling in the full Vault SDK (with its dynamic
// database/lease machinery) is not warranted here.
//
// A secret is one KV v2 path whose data is a map of setting key -> value. Every
// write bumps the path's version; a check-and-set (cas) write makes concurrent
// writers safe. No method ever returns a value to a log or an error; the caller
// receives the value map only at the one place it is needed.
package vault

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// ErrVersionConflict is returned when a check-and-set write loses the race
// (CFG-024).
var ErrVersionConflict = errors.New("vault secret version conflict")

// ErrUnavailable reports that this deployment has no usable Vault connection.
var ErrUnavailable = errors.New("vault is not configured")

// SecretStore is the subset of Vault the admin backend uses. It is an interface
// so the HTTP surface can be tested without a live Vault.
type SecretStore interface {
	// Available reports whether a token and address are configured.
	Available() bool
	// Read returns the current key/value map and its version. A missing path
	// returns an empty map, version 0 and no error.
	Read(ctx context.Context) (map[string]string, int64, error)
	// Write stores the whole map with a check-and-set on cas (0 = must not
	// exist). It returns the new version, or ErrVersionConflict.
	Write(ctx context.Context, data map[string]string, cas int64) (int64, error)
	// Metadata returns the current version and creation time.
	Metadata(ctx context.Context) (int64, time.Time, error)
	// Health probes the Vault server.
	Health(ctx context.Context) error
}

// Config is the bootstrap configuration (L0): it MUST NOT be editable in the UI.
type Config struct {
	Addr       string
	Namespace  string
	CACertPath string
	AuthMount  string
	Role       string
	Token      string
	TokenFile  string
	// Mount is the KV v2 secrets engine mount (default "secret").
	Mount string
	// SecretPath is the path inside the mount (default "telesrv/config").
	SecretPath string
}

// Client is a KV v2 client with a ready token.
type Client struct {
	http      *http.Client
	addr      string
	namespace string
	token     string
	dataPath  string
	metaPath  string
}

// New builds a client. It loads the token from the literal value or the token
// file, and, when neither is present but a role is configured, authenticates
// with the Kubernetes service-account JWT. A client with no token is returned
// with Available()==false rather than erroring, so development mode keeps
// working without Vault.
func New(ctx context.Context, cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.Addr) == "" {
		return &Client{}, nil
	}
	mount := strings.TrimSpace(cfg.Mount)
	if mount == "" {
		mount = "secret"
	}
	path := strings.TrimSpace(cfg.SecretPath)
	if path == "" {
		path = "telesrv/config"
	}
	httpClient, err := httpClient(cfg.CACertPath)
	if err != nil {
		return nil, err
	}
	c := &Client{
		http:      httpClient,
		addr:      strings.TrimRight(cfg.Addr, "/"),
		namespace: strings.TrimSpace(cfg.Namespace),
		dataPath:  mount + "/data/" + path,
		metaPath:  mount + "/metadata/" + path,
	}
	token := strings.TrimSpace(cfg.Token)
	if token == "" && strings.TrimSpace(cfg.TokenFile) != "" {
		if raw, err := os.ReadFile(cfg.TokenFile); err == nil {
			token = strings.TrimSpace(string(raw))
		}
	}
	if token == "" && strings.TrimSpace(cfg.Role) != "" {
		token, err = c.kubernetesLogin(ctx, cfg.AuthMount, cfg.Role)
		if err != nil {
			return nil, err
		}
	}
	c.token = token
	return c, nil
}

// kubernetesLogin exchanges the workload ServiceAccount JWT for a Vault token.
func (c *Client) kubernetesLogin(ctx context.Context, authMount, role string) (string, error) {
	mount := strings.TrimSpace(authMount)
	if mount == "" {
		mount = "kubernetes"
	}
	const jwtPath = "/var/run/secrets/kubernetes.io/serviceaccount/token"
	jwt, err := os.ReadFile(jwtPath)
	if err != nil {
		return "", fmt.Errorf("vault kubernetes auth: read service account token: %w", err)
	}
	body := map[string]string{"role": role, "jwt": strings.TrimSpace(string(jwt))}
	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.addr+"/v1/auth/"+mount+"/login", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	c.setNamespace(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("vault kubernetes auth: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("vault kubernetes auth: status %d", resp.StatusCode)
	}
	var out struct {
		Auth struct {
			ClientToken string `json:"client_token"`
		} `json:"auth"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("vault kubernetes auth: decode: %w", err)
	}
	if out.Auth.ClientToken == "" {
		return "", errors.New("vault kubernetes auth: empty token")
	}
	return out.Auth.ClientToken, nil
}

func (c *Client) Available() bool { return c != nil && c.token != "" && c.addr != "" }

func (c *Client) setNamespace(req *http.Request) {
	if c.namespace != "" {
		req.Header.Set("X-Vault-Namespace", c.namespace)
	}
}

func (c *Client) Read(ctx context.Context) (map[string]string, int64, error) {
	if !c.Available() {
		return nil, 0, ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.addr+"/v1/"+c.dataPath, nil)
	if err != nil {
		return nil, 0, err
	}
	c.auth(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("vault read: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return map[string]string{}, 0, nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("vault read: status %d", resp.StatusCode)
	}
	var out struct {
		Data struct {
			Data     map[string]any `json:"data"`
			Metadata struct {
				Version int64 `json:"version"`
			} `json:"metadata"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, 0, fmt.Errorf("vault read: decode: %w", err)
	}
	return decodeData(out.Data.Data), out.Data.Metadata.Version, nil
}

func (c *Client) Write(ctx context.Context, data map[string]string, cas int64) (int64, error) {
	if !c.Available() {
		return 0, ErrUnavailable
	}
	body := map[string]any{"data": data, "options": map[string]any{"cas": cas}}
	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.addr+"/v1/"+c.dataPath, bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	c.auth(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("vault write: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusBadRequest && bytes.Contains(raw, []byte("check-and-set parameter did not match")) {
		return 0, ErrVersionConflict
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return 0, fmt.Errorf("vault write: status %d", resp.StatusCode)
	}
	var out struct {
		Data struct {
			Version int64 `json:"version"`
		} `json:"data"`
	}
	_ = json.Unmarshal(raw, &out)
	return out.Data.Version, nil
}

func (c *Client) Metadata(ctx context.Context) (int64, time.Time, error) {
	if !c.Available() {
		return 0, time.Time{}, ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.addr+"/v1/"+c.metaPath, nil)
	if err != nil {
		return 0, time.Time{}, err
	}
	c.auth(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("vault metadata: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return 0, time.Time{}, nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return 0, time.Time{}, fmt.Errorf("vault metadata: status %d", resp.StatusCode)
	}
	var out struct {
		Data struct {
			CurrentVersion int64  `json:"current_version"`
			CreatedTime    string `json:"created_time"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return 0, time.Time{}, fmt.Errorf("vault metadata: decode: %w", err)
	}
	created, _ := time.Parse(time.RFC3339Nano, out.Data.CreatedTime)
	return out.Data.CurrentVersion, created, nil
}

func (c *Client) Health(ctx context.Context) error {
	if c == nil || c.addr == "" {
		return ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.addr+"/v1/sys/health", nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode >= 500 {
		return fmt.Errorf("vault health: status %d", resp.StatusCode)
	}
	return nil
}

func (c *Client) auth(req *http.Request) {
	req.Header.Set("X-Vault-Token", c.token)
	c.setNamespace(req)
}

// decodeData converts a Vault data map (JSON-decoded to any) into strings.
func decodeData(in map[string]any) map[string]string {
	out := make(map[string]string, len(in))
	for key, value := range in {
		if s, ok := value.(string); ok {
			out[key] = s
			continue
		}
		if value != nil {
			if encoded, err := json.Marshal(value); err == nil {
				out[key] = string(encoded)
			}
		}
	}
	return out
}

// httpClient builds an HTTP client, trusting an optional CA bundle.
func httpClient(caCertPath string) (*http.Client, error) {
	if strings.TrimSpace(caCertPath) == "" {
		return &http.Client{Timeout: 10 * time.Second}, nil
	}
	pem, err := os.ReadFile(caCertPath)
	if err != nil {
		return nil, fmt.Errorf("vault CA bundle: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("vault CA bundle: no certificates found")
	}
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		},
	}, nil
}
