package postgres

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestMigrationDSNAppliesDeadlineTimeouts(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out := migrationDSN(ctx, "postgres://user:pass@127.0.0.1:15432/telesrv_main?sslmode=disable")
	u, err := url.Parse(out)
	if err != nil {
		t.Fatalf("parse migration DSN: %v", err)
	}
	if u.Scheme != "pgx5" {
		t.Fatalf("scheme = %q, want pgx5", u.Scheme)
	}
	q := u.Query()
	if q.Get("sslmode") != "disable" {
		t.Fatalf("original query lost: %q", out)
	}
	for _, key := range []string{"x-statement-timeout", "connect_timeout", "options"} {
		if q.Get(key) == "" {
			t.Fatalf("migration DSN missing %s: %q", key, out)
		}
	}
	if !strings.Contains(q.Get("options"), "statement_timeout") || !strings.Contains(q.Get("options"), "lock_timeout") {
		t.Fatalf("migration options missing server timeouts: %q", q.Get("options"))
	}
}

func TestMigrationDSNWithoutDeadlineLeavesQueryAlone(t *testing.T) {
	out := migrationDSN(context.Background(), "postgres://user:pass@127.0.0.1:15432/db?sslmode=disable")
	if out != "pgx5://user:pass@127.0.0.1:15432/db?sslmode=disable" {
		t.Fatalf("unexpected migration DSN: %q", out)
	}
}
