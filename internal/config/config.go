package config

import (
	"flag"
	"fmt"
	"os"
	"strconv"
)

const (
	defaultPort        = 8080
	defaultMaxMemory   = 0       // 0 = без лимита
	defaultMaxBodySize = 1 << 20 // 1 Мб = 1048576 байт
)

type Config struct {
	Port        int
	MaxMemory   int64
	MaxBodySize int64
}

func Load() (Config, error) {
	port, err := envInt64("OREDIS_PORT", defaultPort)
	if err != nil {
		return Config{}, err
	}
	maxMemory, err := envInt64("OREDIS_MAX_MEMORY", defaultMaxMemory)
	if err != nil {
		return Config{}, err
	}
	maxBodySize, err := envInt64("OREDIS_MAX_BODY_SIZE", defaultMaxBodySize)
	if err != nil {
		return Config{}, err
	}

	var cfg Config
	flag.IntVar(&cfg.Port, "port", int(port), "HTTP server port")
	flag.Int64Var(&cfg.MaxMemory, "max-memory", maxMemory, "store memory limit in bytes, 0 = unlimited")
	flag.Int64Var(&cfg.MaxBodySize, "max-body-size", maxBodySize, "max request body size in bytes")
	flag.Parse()
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func envInt64(name string, def int64) (int64, error) {
	v := os.Getenv(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q: %w", name, v, err)
	}
	return n, nil
}

func (c Config) validate() error {
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("invalid port %d: must be between 1 and 65535", c.Port)
	}
	if c.MaxMemory < 0 {
		return fmt.Errorf("invalid max-memory %d: must be >= 0", c.MaxMemory)
	}
	if c.MaxBodySize <= 0 {
		return fmt.Errorf("invalid max-body-size %d: must be > 0", c.MaxBodySize)
	}
	return nil
}
