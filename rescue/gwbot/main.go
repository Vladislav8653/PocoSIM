// gwbot — аварийный Telegram-бот шлюза (rescue-слой).
//
// Статический бинарник без внешних зависимостей: работает, даже если Termux,
// Debian chroot и основная платформа сломаны. Только исходящие соединения
// (long polling getUpdates), команды принимаются только от одного chat_id.
//
// Сборка (Termux или любой хост с Go >= 1.21):
//
//	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o gwbot .
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

var version = "0.3.4"

func main() {
	cfgPath := flag.String("c", "/data/gw/rescue/gwbot.conf", "путь к конфигу")
	check := flag.Bool("check", false, "проверить конфиг и связь с Telegram, отправить тестовое сообщение и выйти")
	showVer := flag.Bool("version", false, "напечатать версию")
	flag.Parse()
	if *showVer {
		fmt.Println(version)
		return
	}

	cfg, err := loadConfig(*cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gwbot: конфиг %s: %v\n", *cfgPath, err)
		os.Exit(2)
	}
	time.Local = time.FixedZone(fmt.Sprintf("UTC%+d", cfg.UTCOffset), cfg.UTCOffset*3600)
	ensurePath()
	tg := newTG(cfg)

	if *check {
		os.Exit(runCheck(cfg, tg))
	}

	for _, d := range []string{cfg.LogDir, cfg.StateDir, cfg.SpoolDir, cfg.RunDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			fmt.Fprintf(os.Stderr, "gwbot: mkdir %s: %v\n", d, err)
		}
	}
	setupLog(filepath.Join(cfg.LogDir, "gwbot.log"))
	for _, w := range cfg.warnings {
		log.Print("config: ", w)
	}

	lock, err := lockFile(filepath.Join(cfg.RunDir, "gwbot.lock"))
	if err != nil {
		log.Printf("уже запущен другой экземпляр (%v), выхожу", err)
		os.Exit(3)
	}
	defer lock.Close()

	log.Printf("gwbot %s старт, pid %d, chat_id %d", version, os.Getpid(), cfg.ChatID)
	newBot(cfg, tg).run()
}

// ensurePath: под Magisk/su PATH бывает урезан или указывает в Termux.
func ensurePath() {
	want := []string{"/system/bin", "/system/xbin", "/vendor/bin", "/data/gw/rescue"}
	cur := os.Getenv("PATH")
	have := map[string]bool{}
	for _, p := range filepath.SplitList(cur) {
		have[p] = true
	}
	var add []string
	for _, p := range want {
		if !have[p] {
			add = append(add, p)
		}
	}
	if len(add) > 0 {
		os.Setenv("PATH", strings.Join(append(add, cur), ":"))
	}
}

func lockFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	f.Truncate(0)
	fmt.Fprintf(f, "%d\n", os.Getpid())
	return f, nil
}

func runCheck(cfg *Config, tg *TG) int {
	for _, w := range cfg.warnings {
		fmt.Println("warning:", w)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	me, err := tg.GetMe(ctx)
	if err != nil {
		fmt.Println("getMe: ОШИБКА:", err)
		return 1
	}
	fmt.Printf("OK: бот @%s (id %d)\n", me.Username, me.ID)
	if cfg.ChatID == 0 {
		fmt.Println("chat_id не задан: запустите бота и напишите ему что угодно — он ответит вашим chat_id")
		return 0
	}
	if err := tg.SendMessage(ctx, cfg.ChatID, "✅ gwbot "+version+" -check: связь есть", false); err != nil {
		fmt.Println("sendMessage: ОШИБКА:", err)
		return 1
	}
	fmt.Printf("тестовое сообщение отправлено в chat_id %d\n", cfg.ChatID)
	return 0
}
