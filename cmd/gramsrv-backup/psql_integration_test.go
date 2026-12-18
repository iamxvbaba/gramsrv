package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// psqlIntegrationClient returns a pgClient connected to the database named by
// TELESRV_TEST_POSTGRES_DSN, skipping when psql or the test DSN is unavailable.
func psqlIntegrationClient(t *testing.T) pgClient {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TELESRV_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TELESRV_TEST_POSTGRES_DSN not set")
	}
	if _, err := exec.LookPath("psql"); err != nil {
		t.Skipf("psql not found in PATH: %v", err)
	}
	endpoint, err := parseDSN(dsn)
	if err != nil {
		t.Fatalf("parse TELESRV_TEST_POSTGRES_DSN: %v", err)
	}
	if !strings.Contains(strings.ToLower(endpoint.Database), "test") {
		t.Fatalf("TELESRV_TEST_POSTGRES_DSN database %q must contain \"test\"", endpoint.Database)
	}
	return pgClient{runner: cmdRunner{mode: toolsLocal}, endpoint: endpoint}
}

func psqlIntegrationVersion(t *testing.T, client pgClient) (psqlVersion, string) {
	t.Helper()
	var versionOut, versionErr strings.Builder
	if err := client.runner.run(nil, &versionOut, &versionErr, client.endpoint.env(), "psql", "--version"); err != nil {
		t.Fatalf("psql --version: %v: %s", err, versionErr.String())
	}
	raw := strings.TrimSpace(versionOut.String())
	version, ok := parsePSQLVersion(raw)
	if !ok {
		t.Fatalf("cannot parse psql version %q", raw)
	}
	return version, raw
}

func psqlIntegrationMarkerPayload(marker string) string {
	quoted := `"` + strings.ReplaceAll(marker, `"`, `\"`) + `"`
	return "SET standard_conforming_strings = off;\n" +
		"SELECT 'a\\'b'\n" +
		fmt.Sprintf("\\! echo pwned > %s\n", quoted) +
		"';\n"
}

func TestPSQLSafeRestoreIntegration(t *testing.T) {
	client := psqlIntegrationClient(t)
	version, rawVersion := psqlIntegrationVersion(t, client)
	if !psqlSupportsRestrict(version) {
		t.Skipf("psql %q lacks \\restrict; restore intentionally fails closed", rawVersion)
	}
	valid := "CREATE TEMP TABLE gramsrv_backup_psql_test (id int, note text);\n" +
		"COPY gramsrv_backup_psql_test FROM stdin;\n" +
		"1\t\\! data\n" +
		"2\tnormal\n" +
		"\\.\n" +
		"SELECT $q$\n" +
		"\\! inside dollar quote\n" +
		"$q$;\n"
	if err := client.applySchema(strings.NewReader(valid), client.endpoint.Database); err != nil {
		t.Fatalf("valid restore rejected: %v", err)
	}

	marker := filepath.Join(t.TempDir(), "psql-pwned")
	payload := psqlIntegrationMarkerPayload(marker)
	if err := client.applySchema(strings.NewReader(payload), client.endpoint.Database); err == nil {
		t.Fatal("standard_conforming_strings desync payload was accepted")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("shell command ran during filtered restore")
	}
}

// TestPSQLRestrictBlocksDesyncPayload feeds the desync payload directly to
// psql inside the random-key \restrict/\unrestrict envelope, bypassing the Go
// filter, to verify the psql-side defense against scanner desynchronization.
func TestPSQLRestrictBlocksDesyncPayload(t *testing.T) {
	client := psqlIntegrationClient(t)
	version, rawVersion := psqlIntegrationVersion(t, client)
	if !psqlSupportsRestrict(version) {
		t.Skipf("psql %q lacks \\restrict (needs 17.6/16.10/15.14/14.19/13.22 or newer)", rawVersion)
	}

	marker := filepath.Join(t.TempDir(), "psql-restrict-pwned")
	const token = "gramsrvtesttoken123456"
	script := "\\restrict " + token + "\n" +
		psqlIntegrationMarkerPayload(marker) +
		"\\unrestrict " + token + "\n"
	args := append(client.endpoint.args(),
		"--dbname="+client.endpoint.Database,
		"--no-psqlrc",
		"--quiet",
		"--set=ON_ERROR_STOP=1",
	)
	var errBuf strings.Builder
	err := client.runner.run(strings.NewReader(script), io.Discard, &errBuf, client.endpoint.env(), "psql", args...)
	if err == nil {
		t.Fatal("psql accepted a restricted desync payload")
	}
	if !strings.Contains(errBuf.String(), "restricted") && !strings.Contains(errBuf.String(), "\\unrestrict") {
		t.Fatalf("psql failed for an unexpected reason instead of meta-command restriction: %s", errBuf.String())
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("shell command ran inside psql restricted mode")
	}
}
