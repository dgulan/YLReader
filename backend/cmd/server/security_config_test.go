package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestValidateRuntimeEnvFailClosed(t *testing.T) {
	for _, env := range []string{"", "staging", "production"} {
		if validateRuntimeEnv(env, "", "/tmp/w.sock") == nil {
			t.Fatalf("empty STORAGE_DIR accepted for env=%q", env)
		}
		if validateRuntimeEnv(env, "/data/storage", "") == nil {
			t.Fatalf("empty YREADER_SANDBOX_SOCKETS accepted for env=%q", env)
		}
		if err := validateRuntimeEnv(env, "/data/storage", "/tmp/w.sock"); err != nil {
			t.Fatalf("valid config rejected for env=%q: %v", env, err)
		}
	}
	if err := validateRuntimeEnv("development", "", ""); err != nil {
		t.Fatalf("development env rejected: %v", err)
	}
}

func TestParseSandboxConfig(t *testing.T) {
	// Defaults match ADR-020 / ADR-021 baseline (32 MiB, 64 MiB inflight, 4 concurrent).
	cfg, err := parseSandboxConfig("", "", "")
	if err != nil {
		t.Fatalf("default config rejected: %v", err)
	}
	if cfg.InputLimit != 32<<20 || cfg.InflightBytes != 64<<20 || cfg.MaxConcurrent != 4 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	// Custom valid values.
	cfg, err = parseSandboxConfig(" 16 ", " 64 ", " 8 ")
	if err != nil {
		t.Fatalf("valid custom config rejected: %v", err)
	}
	if cfg.InputLimit != 16<<20 || cfg.InflightBytes != 64<<20 || cfg.MaxConcurrent != 8 {
		t.Fatalf("unexpected custom config: %+v", cfg)
	}

	// Boundary valid values.
	cfg, err = parseSandboxConfig("1", "2", "32")
	if err != nil {
		t.Fatalf("boundary config rejected: %v", err)
	}
	if cfg.InputLimit != 1<<20 || cfg.InflightBytes != 2<<20 || cfg.MaxConcurrent != 32 {
		t.Fatalf("unexpected boundary config: %+v", cfg)
	}

	// Fail-closed on invalid values or violated 2x inflight invariant.
	badCases := [][3]string{
		{"0", "", ""},
		{"-1", "", ""},
		{"33", "", ""},
		{"abc", "", ""},
		{"", "63", ""},
		{"16", "31", ""},
		{"", "0", ""},
		{"", "4097", ""},
		{"", "xyz", ""},
		{"", "", "0"},
		{"", "", "33"},
		{"", "", "many"},
	}
	for _, tc := range badCases {
		if _, err := parseSandboxConfig(tc[0], tc[1], tc[2]); err == nil {
			t.Fatalf("invalid sandbox config accepted: %+v", tc)
		}
	}
}

func TestOpenPostgresPoolSanitizesDSNErrors(t *testing.T) {
	parseCases := []struct {
		name   string
		dsn    string
		secret string
	}{
		{
			name:   "query_password_parse_error",
			dsn:    "postgres://ylreader_app@127.0.0.1:5432/ylreader?password=SYNTH_QUERY_SECRET_991&sslmode=invalid",
			secret: "SYNTH_QUERY_SECRET_991",
		},
		{
			name:   "userinfo_password_parse_error",
			dsn:    "postgres://ylreader_app:SYNTH_USERINFO_SECRET_992@127.0.0.1:5432/ylreader?sslmode=invalid",
			secret: "SYNTH_USERINFO_SECRET_992",
		},
		{
			name:   "kv_password_parse_error",
			dsn:    "host=127.0.0.1 port=5432 user=ylreader_app password=SYNTH_KV_SECRET_993 dbname=ylreader sslmode=invalid",
			secret: "SYNTH_KV_SECRET_993",
		},
	}

	for _, tc := range parseCases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
			pool, err := openPostgresPool(context.Background(), tc.dsn, log)
			if pool != nil {
				pool.Close()
				t.Fatalf("expected nil pool on invalid DSN")
			}
			if err == nil || err.Error() != "invalid DATABASE_URL configuration" {
				t.Fatalf("expected sanitized parse error, got %v", err)
			}
			if strings.Contains(err.Error(), tc.secret) {
				t.Fatalf("returned error leaked secret")
			}
			logged := buf.String()
			if strings.Contains(logged, tc.secret) {
				t.Fatalf("startup log leaked secret: %s", logged)
			}
			if !strings.Contains(logged, `"stage":"parse"`) {
				t.Fatalf("expected parse stage in log, got: %s", logged)
			}
		})
	}

	t.Run("valid_config_control_and_ping_stage_sanitized", func(t *testing.T) {
		const secret = "SYNTH_PING_SECRET_994"
		dsn := "postgres://ylreader_app@127.0.0.1:1/ylreader?password=" + secret + "&sslmode=disable"
		cfg, err := pgxpool.ParseConfig(dsn)
		if err != nil {
			t.Fatalf("expected valid DSN control to parse cleanly: %v", err)
		}
		if cfg.ConnConfig.Password != secret {
			t.Fatalf("expected parsed config to preserve query password for valid DSN")
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var buf bytes.Buffer
		log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
		pool, err := openPostgresPool(ctx, dsn, log)
		if pool != nil {
			pool.Close()
			t.Fatalf("expected nil pool on cancelled ping")
		}
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("expected sanitized canceled ping error, got %v", err)
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(buf.String(), secret) {
			t.Fatalf("ping failure leaked secret")
		}
		if !strings.Contains(buf.String(), `"stage":"ping"`) {
			t.Fatalf("expected ping stage in log, got: %s", buf.String())
		}
	})
}
