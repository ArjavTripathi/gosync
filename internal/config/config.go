package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"fileshare/internal/atomicfile"
)

type Config struct {
	ReplicaID     string `json:"replica_id"`
	Device        string `json:"device"`
	Server        string `json:"server,omitempty"`
	Token         string `json:"token,omitempty"`
	RescanSeconds int    `json:"rescan_seconds,omitempty"`
	DebounceMs    int    `json:"debounce_ms,omitempty"`
}

func New() Config {
	b := make([]byte, 6)
	rand.Read(b)
	host, _ := os.Hostname()
	return Config{
		ReplicaID:     hex.EncodeToString(b),
		Device:        SanitizeDevice(host),
		RescanSeconds: 300,
		DebounceMs:    500,
	}
}

func SanitizeDevice(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "device"
	}
	return b.String()
}

func Load(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	if c.ReplicaID == "" {
		return Config{}, fmt.Errorf("config %s has no replica_id", path)
	}
	if c.Device == "" {
		c.Device = "device"
	}
	if c.RescanSeconds <= 0 {
		c.RescanSeconds = 300
	}
	if c.DebounceMs <= 0 {
		c.DebounceMs = 500
	}
	return c, nil
}

func Save(path string, c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteBytes(path, append(b, '\n'), 0o600)
}
