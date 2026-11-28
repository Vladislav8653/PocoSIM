package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// capBuf — буфер с ограничением размера (вывод команд не должен съесть память).
type capBuf struct {
	b     bytes.Buffer
	max   int
	trunc bool
}

func (c *capBuf) Write(p []byte) (int, error) {
	room := c.max - c.b.Len()
	switch {
	case room <= 0:
		c.trunc = c.trunc || len(p) > 0
	case len(p) > room:
		c.b.Write(p[:room])
		c.trunc = true
	default:
		c.b.Write(p)
	}
	return len(p), nil
}

func (c *capBuf) String() string {
	if c.trunc {
		return c.b.String() + "\n…[вывод обрезан]"
	}
	return c.b.String()
}

// run выполняет команду с таймаутом. Процесс запускается в своей группе,
// по таймауту убивается вся группа (иначе дети sh -c держат pipe и Wait висит).
func run(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 3 * time.Second
	buf := &capBuf{max: 256 << 10}
	cmd.Stdout, cmd.Stderr = buf, buf // один и тот же writer => Write не вызывается конкурентно
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("таймаут %s", timeout)
	}
	return buf.String(), err
}

func readTrim(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func writeAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func getprop(name string) string {
	out, err := run(3*time.Second, "getprop", name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func sysUptime() time.Duration {
	f := strings.Fields(readTrim("/proc/uptime"))
	if len(f) == 0 {
		return 0
	}
	s, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return 0
	}
	return time.Duration(s * float64(time.Second))
}

func loadavg() string {
	f := strings.Fields(readTrim("/proc/loadavg"))
	if len(f) < 3 {
		return "-"
	}
	return strings.Join(f[:3], " ")
}

func fmtDur(d time.Duration) string {
	d = d.Round(time.Second)
	days := d / (24 * time.Hour)
	d -= days * 24 * time.Hour
	h := d / time.Hour
	d -= h * time.Hour
	m := d / time.Minute
	s := (d - m*time.Minute) / time.Second
	switch {
	case days > 0:
		return fmt.Sprintf("%dд %dч %02dм", days, h, m)
	case h > 0:
		return fmt.Sprintf("%dч %02dм", h, m)
	default:
		return fmt.Sprintf("%dм %02dс", m, s)
	}
}

func battery() string {
	const d = "/sys/class/power_supply/battery/"
	s := orDash(readTrim(d+"capacity")) + "% " + readTrim(d+"status")
	if t, err := strconv.Atoi(readTrim(d + "temp")); err == nil {
		s += fmt.Sprintf(", %.1f°C", float64(t)/10)
	}
	if v, err := strconv.Atoi(readTrim(d + "voltage_now")); err == nil {
		s += fmt.Sprintf(", %.2f В", float64(v)/1e6)
	}
	if c, err := strconv.Atoi(readTrim(d + "current_now")); err == nil {
		s += fmt.Sprintf(", %d мА", c/1000)
	}
	var src []string
	for _, n := range []string{"usb", "ac", "wireless"} {
		if readTrim("/sys/class/power_supply/"+n+"/online") == "1" {
			src = append(src, n)
		}
	}
	if len(src) > 0 {
		s += ", питание: " + strings.Join(src, "+")
	} else {
		s += ", ОТ БАТАРЕИ"
	}
	return s
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// tailFile возвращает последние n строк (читает не больше 256 КБ с конца).
func tailFile(path string, n int) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	const max = 256 << 10
	var off int64
	if st.Size() > max {
		off = st.Size() - max
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return "", err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if off > 0 && len(lines) > 1 {
		lines = lines[1:] // первая строка обрезана
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n"), nil
}

// rotWriter — лог с ротацией по размеру (один архив .1).
type rotWriter struct {
	mu   sync.Mutex
	path string
	max  int64
	f    *os.File
	size int64
}

func (w *rotWriter) open() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	w.f, w.size = f, st.Size()
	return nil
}

func (w *rotWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f != nil && w.size+int64(len(p)) > w.max {
		w.f.Close()
		w.f = nil
		os.Rename(w.path, w.path+".1")
	}
	if w.f == nil {
		if err := w.open(); err != nil {
			return os.Stderr.Write(p)
		}
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

func setupLog(path string) {
	log.SetOutput(&rotWriter{path: path, max: 1 << 20})
	log.SetFlags(log.LstdFlags)
}
