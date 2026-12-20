package config

import (
	"log/slog"
	"testing"
	"time"
)

func TestConfig(t *testing.T) {
	t.Setenv("MINIFLUX_URL", "https://miniflux.example/subpath")
	t.Setenv("MINIFLUX_API_KEY", "secret-token")
	t.Setenv("LISTEN_ADDR", "127.0.0.1:8080")
	t.Setenv("LOG_LEVEL", "debug")
	t.Setenv("MAX_CONTENT_LENGTH", "15")
	t.Setenv("MINIFLUX_TIMEOUT", "2s")
	c, err := Load()
	if err != nil || c.LogLevel != slog.LevelDebug || c.Timeout != 2*time.Second || c.MaxLength != 15 {
		t.Fatalf("config: %v", err)
	}
	for key, values := range map[string][]string{
		"MINIFLUX_URL":       {"", "invalid", "ftp://host", "https://user:pass@host", "http://host:99999", "https://host/?k=v"},
		"MINIFLUX_API_KEY":   {"", "a\nb"},
		"LOG_LEVEL":          {"verbose"},
		"MINIFLUX_TIMEOUT":   {"0s", "1", "-1s"},
		"MAX_CONTENT_LENGTH": {"0", "-1", "bad"},
		"LISTEN_ADDR":        {"", "no-port"},
	} {
		t.Run(key, func(t *testing.T) {
			for _, v := range values {
				t.Setenv(key, v)
				if _, err := Load(); err == nil {
					t.Errorf("accepted invalid %s", key)
				}
			}
		})
	}
}
