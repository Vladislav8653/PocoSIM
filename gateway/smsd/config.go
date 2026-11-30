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

// Config — /data/gw/secrets/smsbot.conf (key=value, права 600). Токен — отдельного бота,
// не аварийного: SMS идут своим потоком и не смешиваются с уведомлениями о системе.
type Config struct {
	Token     string
	ChatID    int64 // 0 = взять chat_id из конфига аварийного бота
	DNS       []string
	APIIP     string
	AllowTo   []string // префиксы номеров, на которые разрешена отправка
	SimSlot   int      // слот SIM (0/1), как phone_id в gateway.conf
	UTCOffset int
	MaxAge    time.Duration // /sms старше этого (пришли, пока телефон был офлайн) не выполняются
	StateDir  string
	Outbox    string // очередь аварийного бота: туда — сообщения о пропаже/появлении SIM
	GWBotConf string

	warnings []string
}

func defaultConfig() *Config {
	return &Config{
		DNS:       []string{"1.1.1.1:53", "8.8.8.8:53", "77.88.8.8:53"},
		APIIP:     "149.154.167.220",
		AllowTo:   []string{"+375", "80"},
		SimSlot:   1,
		UTCOffset: 3,
		MaxAge:    10 * time.Minute,
		StateDir:  "/data/gw/state",
		Outbox:    "/data/gw/spool/outbox",
		GWBotConf: "/data/gw/rescue/gwbot.conf",
	}
}

func loadConfig(path string) (*Config, error) {
	c := defaultConfig()
	if err := readKV(path, func(k, v string) error { return c.set(k, v) }, c); err != nil {
		return nil, err
	}
	if c.Token == "" || !strings.Contains(c.Token, ":") {
		return nil, errors.New("не задан token (формат 123456789:AA...)")
	}
	if c.ChatID == 0 {
		// тот же владелец, что у аварийного бота
		_ = readKV(c.GWBotConf, func(k, v string) error {
			if k == "chat_id" {
				c.ChatID, _ = strconv.ParseInt(v, 10, 64)
			}
			return nil
		}, nil)
	}
	return c, nil
}

func readKV(path string, set func(k, v string) error, c *Config) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && c != nil && st.Mode().Perm()&0o077 != 0 {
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
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if err := set(k, v); err != nil && c != nil {
			c.warn("строка %d (%s): %v", n, k, err)
		}
	}
	return sc.Err()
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
	case "allow_to":
		c.AllowTo = splitList(v)
	case "sim_slot":
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 1 {
			return errors.New("нужно 0 или 1")
		}
		c.SimSlot = n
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
	case "state_dir":
		c.StateDir = v
	case "outbox":
		c.Outbox = v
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
