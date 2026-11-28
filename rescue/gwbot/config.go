package main

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config — нарочно плоский key=value, а не gateway.yaml: аварийный слой
// не должен зависеть от большого конфига, который правится через apply.
// Неизвестные ключи и ошибки в необязательных полях — предупреждения,
// а не отказ запуска: опечатка не должна убивать аварийный канал.
type Config struct {
	Token      string
	ChatID     int64 // 0 = режим настройки: бот только сообщает chat_id
	DNS        []string
	APIIP      string // запасной IP api.telegram.org, если DNS не работает
	AllowShell bool
	Shell      string
	GW         string // путь к rescue-утилите gw
	LogDir     string
	StateDir   string
	SpoolDir   string
	RunDir     string
	GetRoots   []string
	UTCOffset  int
	MaxAge     time.Duration

	warnings []string
}

func defaultConfig() *Config {
	return &Config{
		DNS:       []string{"1.1.1.1:53", "8.8.8.8:53", "77.88.8.8:53"},
		APIIP:     "149.154.167.220",
		Shell:     "/system/bin/sh",
		GW:        "/data/gw/rescue/gw",
		LogDir:    "/data/gw/log",
		StateDir:  "/data/gw/state",
		SpoolDir:  "/data/gw/spool/outbox",
		RunDir:    "/data/gw/run",
		GetRoots:  []string{"/data/gw", "/sdcard", "/data/local/tmp"},
		UTCOffset: 3,
		MaxAge:    60 * time.Minute,
	}
}

func loadConfig(path string) (*Config, error) {
	c := defaultConfig()
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Mode().Perm()&0o077 != 0 {
		c.warn("%s доступен не только владельцу (%o) — сделайте chmod 600", path, st.Mode().Perm())
	}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			c.warn("строка %d: нет '='", n)
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if err := c.set(k, v); err != nil {
			c.warn("строка %d (%s): %v", n, k, err)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if c.Token == "" || !strings.Contains(c.Token, ":") {
		return nil, errors.New("не задан token (формат 123456789:AA...)")
	}
	return c, nil
}

func (c *Config) warn(format string, a ...any) {
	c.warnings = append(c.warnings, fmt.Sprintf(format, a...))
}

func (c *Config) set(k, v string) error {
	switch k {
	case "token":
		c.Token = v
	case "chat_id":
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return err
		}
		c.ChatID = id
	case "dns":
		c.DNS = nil
		for _, s := range splitList(v) {
			if _, _, err := net.SplitHostPort(s); err != nil {
				s = net.JoinHostPort(s, "53")
			}
			c.DNS = append(c.DNS, s)
		}
	case "api_ip":
		c.APIIP = v
	case "allow_shell":
		c.AllowShell = v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes")
	case "shell":
		c.Shell = v
	case "gw":
		c.GW = v
	case "log_dir":
		c.LogDir = v
	case "state_dir":
		c.StateDir = v
	case "spool_dir":
		c.SpoolDir = v
	case "run_dir":
		c.RunDir = v
	case "get_roots":
		c.GetRoots = splitList(v)
	case "utc_offset":
		n, err := strconv.Atoi(v)
		if err != nil {
			return err
		}
		c.UTCOffset = n
	case "max_age_min":
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return errors.New("нужно положительное число минут")
		}
		c.MaxAge = time.Duration(n) * time.Minute
	default:
		return errors.New("неизвестный ключ")
	}
	return nil
}

func splitList(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
