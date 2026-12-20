package config

import (
	"errors"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Endpoint   string
	APIKey     string
	ListenAddr string
	LogLevel   slog.Level
	Timeout    time.Duration
	MaxLength  int
}

func Load() (Config, error) {
	env := func(name, fallback string) string {
		if v, ok := os.LookupEnv(name); ok {
			return v
		}
		return fallback
	}
	c := Config{
		Endpoint:   os.Getenv("MINIFLUX_URL"),
		APIKey:     os.Getenv("MINIFLUX_API_KEY"),
		ListenAddr: env("LISTEN_ADDR", ":8080"),
	}
	u, err := url.Parse(c.Endpoint)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return c, errors.New("MINIFLUX_URL must be an HTTP(S) base URL without credentials, query or fragment")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return c, errors.New("invalid MINIFLUX_URL port")
		}
	}
	if c.APIKey == "" || strings.ContainsFunc(c.APIKey, func(r rune) bool { return r < 33 || r > 126 }) {
		return c, errors.New("missing or invalid MINIFLUX_API_KEY")
	}
	if _, err := net.ResolveTCPAddr("tcp", c.ListenAddr); err != nil || c.ListenAddr == "" {
		return c, errors.New("invalid LISTEN_ADDR")
	}
	if err := c.LogLevel.UnmarshalText([]byte(env("LOG_LEVEL", "info"))); err != nil {
		return c, errors.New("invalid LOG_LEVEL")
	}
	c.Timeout, err = time.ParseDuration(env("MINIFLUX_TIMEOUT", "15s"))
	if err != nil || c.Timeout <= 0 {
		return c, errors.New("invalid MINIFLUX_TIMEOUT")
	}
	c.MaxLength, err = strconv.Atoi(env("MAX_CONTENT_LENGTH", "20000"))
	if err != nil || c.MaxLength < 1 {
		return c, errors.New("invalid MAX_CONTENT_LENGTH")
	}
	return c, nil
}
