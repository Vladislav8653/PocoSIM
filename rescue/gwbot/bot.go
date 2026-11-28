package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const pollTimeout = 50 // секунд, long polling

type confirmReq struct {
	args  []string
	code  string
	until time.Time
}

type Bot struct {
	cfg     *Config
	tg      *TG
	started time.Time
	offset  int64
	pending map[string]*confirmReq
	unauth  map[int64]time.Time
}

func newBot(cfg *Config, tg *TG) *Bot {
	return &Bot{
		cfg:     cfg,
		tg:      tg,
		started: time.Now(),
		pending: map[string]*confirmReq{},
		unauth:  map[int64]time.Time{},
	}
}

func (b *Bot) statePath(name string) string { return filepath.Join(b.cfg.StateDir, name) }

func (b *Bot) run() {
	b.offset = b.loadOffset()
	b.enqueue(b.startupText())
	go b.outboxLoop()

	backoff := 5 * time.Second
	for {
		ctx, cancel := context.WithTimeout(context.Background(), (pollTimeout+25)*time.Second)
		ups, err := b.tg.GetUpdates(ctx, b.offset, pollTimeout)
		cancel()
		if err != nil {
			wait := backoff
			if backoff < time.Minute {
				backoff *= 2
			}
			var ae *APIError
			if errors.As(err, &ae) {
				switch {
				case ae.RetryAfter > 0:
					wait = time.Duration(ae.RetryAfter) * time.Second
				case ae.Code == 401 || ae.Code == 404:
					wait = 5 * time.Minute // неверный токен — не долбим API
				case ae.Code == 409 && strings.Contains(ae.Desc, "webhook"):
					dctx, dcancel := context.WithTimeout(context.Background(), 20*time.Second)
					log.Printf("включён webhook, удаляю: %v", b.tg.DeleteWebhook(dctx))
					dcancel()
					wait = time.Second
				case ae.Code == 409:
					wait = 30 * time.Second // тот же токен опрашивает кто-то ещё
				}
			}
			log.Printf("getUpdates: %v; повтор через %s", err, wait)
			time.Sleep(wait)
			continue
		}
		backoff = 5 * time.Second
		b.touchAlive()
		for _, u := range ups {
			if u.UpdateID < b.offset {
				continue
			}
			// Сначала фиксируем offset на диске, потом выполняем: команда,
			// перезагрузившая телефон, не должна выполниться повторно после старта.
			b.offset = u.UpdateID + 1
			b.saveOffset()
			if u.Message != nil {
				b.safeHandle(u.Message)
			}
		}
	}
}

func (b *Bot) safeHandle(m *Message) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("panic: %v\n%s", r, debug.Stack())
			b.sendText(fmt.Sprintf("Внутренняя ошибка бота: %v", r))
		}
	}()
	b.handle(m)
}

func (b *Bot) handle(m *Message) {
	if b.cfg.ChatID == 0 {
		log.Printf("режим настройки: сообщение от chat_id %d", m.Chat.ID)
		b.deliverTo(m.Chat.ID, fmt.Sprintf(
			"Режим настройки gwbot. Ваш chat_id: <code>%d</code>\nДобавьте в gwbot.conf строку <code>chat_id=%d</code> и перезапустите бота.",
			m.Chat.ID, m.Chat.ID), true)
		return
	}
	if m.Chat.ID != b.cfg.ChatID {
		b.unauthorized(m)
		return
	}
	if m.Document != nil {
		b.receiveFile(m)
		return
	}
	text := strings.TrimSpace(m.Text)
	if !strings.HasPrefix(text, "/") {
		b.sendText("Команды: /help")
		return
	}
	fields := strings.Fields(text)
	cmd := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	if i := strings.IndexByte(cmd, '@'); i >= 0 {
		cmd = cmd[:i]
	}
	args := fields[1:]
	rest := strings.TrimSpace(strings.TrimPrefix(text, fields[0]))

	if age := time.Since(time.Unix(m.Date, 0)); age > b.cfg.MaxAge {
		b.sendText(fmt.Sprintf("Команда /%s отправлена %s назад — устарела, пропускаю.", cmd, fmtDur(age)))
		return
	}
	if cmd == "sh" {
		log.Printf("команда /sh (%d символов)", len(rest))
	} else {
		log.Printf("команда /%s %q", cmd, args)
	}

	switch cmd {
	case "start", "help":
		b.cmdHelp()
	case "status":
		b.cmdStatus()
	case "log":
		b.cmdLog(args)
	case "get":
		b.cmdGet(args)
	case "restart":
		b.cmdRestart(args)
	case "net":
		b.cmdNet(args)
	case "rollback":
		b.confirmOr("rollback", args, func(a []string) { b.gwOut("rollback") })
	case "confirm":
		b.gwOut("confirm")
	case "svc":
		if len(args) == 0 {
			b.gwOut("svc", "status")
			return
		}
		if len(args) != 2 || (args[0] != "start" && args[0] != "stop" && args[0] != "restart") {
			b.sendText("Использование: /svc [start|stop|restart <имя>]")
			return
		}
		b.gwOut("svc", args[0], args[1])
	case "ts":
		sub := "status"
		if len(args) > 0 {
			sub = args[0]
		}
		switch sub {
		case "status", "ip", "netcheck", "version":
			b.gwOut("ts", sub)
		case "ping":
			if len(args) != 2 {
				b.sendText("Использование: /ts ping <узел>")
				return
			}
			b.gwOut("ts", "ping", "-c", "3", args[1])
		default:
			b.sendText("Использование: /ts [status|ip|netcheck|version|ping <узел>]")
		}
	case "sshkey":
		if len(args) == 0 {
			b.gwOut("ssh-key", "list")
			return
		}
		if len(args) != 1 || (!nameRe.MatchString(args[0]) && !isCode(args[0])) {
			b.sendText("Использование: /sshkey [файл.pub из incoming]")
			return
		}
		b.confirmOr("sshkey", args, func(a []string) {
			b.gwOut("ssh-key", "add-file", filepath.Join(b.incomingDir(), a[0]))
		})
	case "releases":
		b.gwOut("list")
	case "apply":
		if len(args) == 0 {
			b.sendText("Использование: /apply <версия> [секунд до автоотката]")
			return
		}
		b.confirmOr("apply", args, func(a []string) { b.gwOut(append([]string{"apply"}, a...)...) })
	case "install":
		if len(args) < 1 || len(args) > 2 || !nameRe.MatchString(args[0]) {
			b.sendText("Использование: /install <файл из incoming> [версия]")
			return
		}
		b.gwOut(append([]string{"install", filepath.Join(b.incomingDir(), args[0])}, args[1:]...)...)
	case "botupdate":
		if len(args) != 1 || (!nameRe.MatchString(args[0]) && !isCode(args[0])) {
			b.sendText("Использование: /botupdate <файл из incoming>")
			return
		}
		b.confirmOr("botupdate", args, func(a []string) {
			b.gwOut("bot-update", filepath.Join(b.incomingDir(), a[0]))
		})
	case "safe":
		if len(args) == 0 || args[0] == "status" {
			b.gwOut("safe", "status")
			return
		}
		if !isCode(args[len(args)-1]) && (len(args) != 1 || (args[0] != "on" && args[0] != "off")) {
			b.sendText("Использование: /safe [on|off]")
			return
		}
		b.confirmOr("safe", args, func(a []string) { b.gwOut("safe", a[0]) })
	case "reboot":
		if len(args) > 0 && !isCode(args[len(args)-1]) && args[0] != "safe" {
			b.sendText("Использование: /reboot [safe]")
			return
		}
		b.confirmOr("reboot", args, b.doReboot)
	case "sh":
		b.cmdSh(rest)
	default:
		b.sendText("Неизвестная команда /" + cmd + ". Список: /help")
	}
}

func (b *Bot) cmdHelp() {
	b.sendHTML("<b>gwbot " + version + "</b> — аварийный канал\n" +
		"/status — состояние телефона и шлюза\n" +
		"/log [имя] [N] — список логов или последние N строк\n" +
		"/get &lt;путь&gt; — прислать файл\n" +
		"/restart &lt;bot|сервис&gt; — перезапуск\n" +
		"/net [status | wifi on|off | data on|off] — сеть (с подтверждением и автооткатом)\n" +
		"\n<b>Связь</b>\n" +
		"/svc [start|stop|restart &lt;имя&gt;] — сервисы tailscaled, gwsshd\n" +
		"/ts [status|ip|netcheck|ping &lt;узел&gt;] — Tailscale\n" +
		"/sshkey [файл.pub] — ключи SSH (добавление — с подтверждением)\n" +
		"\n<b>Релизы</b>\n" +
		"/releases — список (current / previous / pending)\n" +
		"/install &lt;файл&gt; [версия] — релиз из присланного файла (.tgz)\n" +
		"/apply &lt;версия&gt; [сек] — включить; без /confirm за 10 мин — автооткат\n" +
		"/confirm — подтвердить применённый релиз\n" +
		"/rollback — откат на предыдущий релиз (с подтверждением)\n" +
		"/safe [on|off] — безопасный режим (только бот и SSH)\n" +
		"/botupdate &lt;файл&gt; — обновить бота (откат, если не выйдет на связь)\n" +
		"Файл, присланный боту, сохраняется в /data/gw/incoming/\n\n" +
		"/reboot [safe] — перезагрузка (с подтверждением); safe — в безопасный режим\n" +
		"/sh &lt;команда&gt; — shell от root (только при allow_shell=1)")
}

func (b *Bot) cmdStatus() {
	var sb strings.Builder
	sb.WriteString(b.builtinStatus())
	out, err := run(30*time.Second, b.cfg.GW, "status")
	sb.WriteString("\n")
	if err != nil {
		fmt.Fprintf(&sb, "[gw status: %v]\n", err)
	}
	sb.WriteString(out)
	b.sendPre("status", sb.String())
}

// builtinStatus не зависит ни от чего, кроме /proc, /sys и пары системных утилит.
func (b *Bot) builtinStatus() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "gwbot %s, pid %d, работает %s\n", version, os.Getpid(), fmtDur(time.Since(b.started)))
	fmt.Fprintf(&sb, "время: %s\n", time.Now().Format("2006-01-02 15:04:05 MST"))
	fmt.Fprintf(&sb, "uptime: %s, load: %s\n", fmtDur(sysUptime()), loadavg())
	fmt.Fprintf(&sb, "boot reason: %s\n", orDash(getprop("sys.boot.reason")))
	fmt.Fprintf(&sb, "батарея: %s\n", battery())
	if out, err := run(5*time.Second, "ip", "route", "get", "1.1.1.1"); err == nil {
		fmt.Fprintf(&sb, "маршрут: %s\n", firstLine(out))
	} else {
		fmt.Fprintf(&sb, "маршрут: нет (%v)\n", err)
	}
	if n := b.outboxCount(); n > 0 {
		fmt.Fprintf(&sb, "outbox: %d неотправленных\n", n)
	}
	return sb.String()
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func (b *Bot) cmdLog(args []string) {
	if len(args) == 0 {
		ents, err := os.ReadDir(b.cfg.LogDir)
		if err != nil {
			b.sendText(err.Error())
			return
		}
		var sb strings.Builder
		for _, e := range ents {
			if fi, err := e.Info(); err == nil && !e.IsDir() {
				fmt.Fprintf(&sb, "%-24s %8d  %s\n", e.Name(), fi.Size(), fi.ModTime().Format("01-02 15:04"))
			}
		}
		b.sendPre("логи ("+b.cfg.LogDir+")", sb.String())
		return
	}
	name := args[0]
	if !nameRe.MatchString(name) {
		b.sendText("Недопустимое имя лога")
		return
	}
	n := 40
	if len(args) > 1 {
		if v, err := strconv.Atoi(args[1]); err == nil && v > 0 {
			n = min(v, 300)
		}
	}
	p := filepath.Join(b.cfg.LogDir, name)
	if !fileExists(p) && fileExists(p+".log") {
		p += ".log"
	}
	out, err := tailFile(p, n)
	if err != nil {
		b.sendText(err.Error())
		return
	}
	b.sendPre(fmt.Sprintf("%s (последние %d)", filepath.Base(p), n), out)
}

func (b *Bot) cmdGet(args []string) {
	if len(args) != 1 {
		b.sendText("Использование: /get <путь> (относительный путь — от каталога логов)")
		return
	}
	p := args[0]
	if !filepath.IsAbs(p) {
		p = filepath.Join(b.cfg.LogDir, p)
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(p))
	if err != nil {
		b.sendText(err.Error())
		return
	}
	if !b.cfg.AllowShell && !b.underRoots(real) {
		b.sendText("Путь вне разрешённых (get_roots): " + strings.Join(b.cfg.GetRoots, ", "))
		return
	}
	st, err := os.Stat(real)
	if err != nil {
		b.sendText(err.Error())
		return
	}
	if st.IsDir() {
		b.sendText("Это каталог")
		return
	}
	if st.Size() > 49<<20 {
		b.sendText(fmt.Sprintf("Файл %d МБ — больше лимита Bot API (50 МБ)", st.Size()>>20))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := b.tg.SendDocument(ctx, b.cfg.ChatID, real, real); err != nil {
		b.sendText("sendDocument: " + err.Error())
	}
}

// incomingDir — куда складываются присланные боту файлы (рядом со state: /data/gw/incoming).
func (b *Bot) incomingDir() string {
	return filepath.Join(filepath.Dir(b.cfg.StateDir), "incoming")
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func (b *Bot) receiveFile(m *Message) {
	d := m.Document
	name := unsafeName.ReplaceAllString(filepath.Base(d.FileName), "_")
	if name == "" || name[0] == '.' {
		name = "file_" + strconv.FormatInt(m.MessageID, 10)
	}
	if d.FileSize > 20<<20 {
		b.sendText(fmt.Sprintf("Файл %d МБ: Bot API отдаёт ботам файлы только до 20 МБ", d.FileSize>>20))
		return
	}
	dir := b.incomingDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		b.sendText(err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	n, err := b.tg.DownloadFile(ctx, d.FileID, filepath.Join(dir, name))
	if err != nil {
		b.sendText("Не удалось скачать: " + err.Error())
		return
	}
	log.Printf("получен файл %s (%d байт)", name, n)
	b.sendHTML(fmt.Sprintf("Сохранён <code>%s</code> (%d байт).\nРелиз: <code>/install %s [версия]</code>\nБот: <code>/botupdate %s</code>",
		esc(filepath.Join(dir, name)), n, esc(name), esc(name)))
}

func (b *Bot) underRoots(p string) bool {
	for _, r := range b.cfg.GetRoots {
		rr, err := filepath.EvalSymlinks(r)
		if err != nil {
			rr = filepath.Clean(r)
		}
		if p == rr || strings.HasPrefix(p, rr+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (b *Bot) cmdRestart(args []string) {
	if len(args) != 1 {
		b.sendText("Использование: /restart <bot|сервис>")
		return
	}
	if args[0] == "bot" || args[0] == "gwbot" {
		b.sendText("Перезапускаю бота…")
		b.ackNow()
		log.Print("перезапуск по команде")
		os.Exit(0) // run-gwbot.sh поднимет заново
	}
	b.gwOut("restart", args[0])
}

func (b *Bot) cmdNet(args []string) {
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		b.gwOut("net", "status")
		return
	}
	if !isCode(args[len(args)-1]) {
		if len(args) != 2 || (args[0] != "wifi" && args[0] != "data") || (args[1] != "on" && args[1] != "off") {
			b.sendText("Использование: /net [status | wifi on|off | data on|off]")
			return
		}
	}
	b.confirmOr("net", args, func(a []string) { b.gwOut(append([]string{"net"}, a...)...) })
}

func (b *Bot) cmdSh(rest string) {
	if !b.cfg.AllowShell {
		b.sendText("/sh отключён (allow_shell=0 в gwbot.conf)")
		return
	}
	if rest == "" {
		b.sendText("Использование: /sh <команда>")
		return
	}
	out, err := run(120*time.Second, b.cfg.Shell, "-c", rest)
	status := "exit 0"
	if err != nil {
		status = err.Error()
	}
	title := []rune("$ " + rest)
	if len(title) > 80 {
		title = append(title[:80], '…')
	}
	b.sendPre(string(title)+"  ["+status+"]", out)
}

var argRe = regexp.MustCompile(`^[A-Za-z0-9._:/@+-]+$`)

// gwOut вызывает rescue-утилиту gw. Аргументы передаются как argv, без shell.
func (b *Bot) gwOut(args ...string) {
	for _, a := range args {
		if !argRe.MatchString(a) {
			b.sendText("Недопустимый аргумент: " + a)
			return
		}
	}
	out, err := run(90*time.Second, b.cfg.GW, args...)
	if err != nil {
		out += "\n[" + err.Error() + "]"
	}
	b.sendPre("gw "+strings.Join(args, " "), out)
}

// confirmOr: опасная команда без кода — выдаёт одноразовый код;
// та же команда с верным кодом (последним аргументом) — выполняет.
// Коды живут только в памяти: после перезапуска бота старый код недействителен.
func (b *Bot) confirmOr(name string, args []string, fn func([]string)) {
	if n := len(args); n > 0 && isCode(args[n-1]) {
		p := b.pending[name]
		if p != nil && p.code == args[n-1] && time.Now().Before(p.until) {
			delete(b.pending, name)
			fn(p.args)
			return
		}
		b.sendText("Неверный или просроченный код. Повторите команду без кода.")
		return
	}
	code := newCode()
	b.pending[name] = &confirmReq{args: args, code: code, until: time.Now().Add(90 * time.Second)}
	desc := strings.TrimSpace("/" + name + " " + strings.Join(args, " "))
	b.sendHTML(fmt.Sprintf("Подтвердите <b>%s</b>: отправьте <code>/%s %s</code> в течение 90 с.", esc(desc), name, code))
}

func isCode(s string) bool {
	if len(s) != 4 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func newCode() string {
	var x [2]byte
	rand.Read(x[:])
	return strconv.Itoa(1000 + int(binary.BigEndian.Uint16(x[:]))%9000)
}

func (b *Bot) doReboot(args []string) {
	safe := len(args) > 0 && args[0] == "safe"
	if safe {
		if err := os.WriteFile(b.statePath("safe_once"), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600); err != nil {
			b.sendText("Не удалось записать safe_once: " + err.Error())
			return
		}
	}
	if safe {
		b.sendText("Перезагружаюсь в безопасный режим…")
	} else {
		b.sendText("Перезагружаюсь…")
	}
	b.ackNow()
	log.Printf("перезагрузка по команде (safe=%v)", safe)
	syscall.Sync()
	if out, err := run(30*time.Second, "svc", "power", "reboot", "gwbot"); err != nil {
		log.Printf("svc power reboot: %v %s", err, out)
	}
	time.Sleep(60 * time.Second)
	log.Print("svc не перезагрузил телефон, пробую reboot")
	run(15*time.Second, "reboot")
	time.Sleep(30 * time.Second)
	log.Print("reboot не сработал, пробую системный вызов")
	err := hardReboot()
	b.sendText(fmt.Sprintf("Перезагрузка не удалась: %v", err))
}

func (b *Bot) unauthorized(m *Message) {
	if t, ok := b.unauth[m.Chat.ID]; ok && time.Since(t) < 10*time.Minute {
		return
	}
	b.unauth[m.Chat.ID] = time.Now()
	who := ""
	if m.From != nil {
		who = fmt.Sprintf(" (@%s, %s)", m.From.Username, m.From.FirstName)
	}
	txt := []rune(m.Text)
	if len(txt) > 100 {
		txt = txt[:100]
	}
	log.Printf("сообщение от чужого chat_id %d%s", m.Chat.ID, who)
	// чужому ничего не отвечаем, владельца предупреждаем
	b.enqueue(fmt.Sprintf("⚠️ Боту написал чужой chat_id %d%s: %s", m.Chat.ID, who, string(txt)))
}

func (b *Bot) startupText() string {
	up := sysUptime()
	kind := "перезапуск бота"
	if up > 0 && up < 15*time.Minute {
		kind = "загрузка системы"
	}
	reason := getprop("sys.boot.reason")
	if reason == "" {
		reason = getprop("ro.boot.bootreason")
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "🟢 gwbot %s: %s\n", version, kind)
	fmt.Fprintf(&sb, "uptime: %s, boot reason: %s\n", fmtDur(up), orDash(reason))
	fmt.Fprintf(&sb, "батарея: %s\n", battery())
	// bootcount здесь не показываем: бот стартует раньше gw boot, значение было бы прошлым
	if fileExists(b.statePath("safe_mode")) {
		sb.WriteString("⚠️ БЕЗОПАСНЫЙ РЕЖИМ\n")
	}
	return sb.String()
}

// ---- отправка ----

func (b *Bot) sendText(s string) {
	for _, ch := range splitText(s, 3900) {
		b.deliverTo(b.cfg.ChatID, ch, false)
	}
}

func (b *Bot) sendHTML(s string) { b.deliverTo(b.cfg.ChatID, s, true) }

func (b *Bot) sendPre(title, body string) {
	body = strings.TrimRight(body, "\n")
	if strings.TrimSpace(body) == "" {
		body = "(пусто)"
	}
	// лимит Bot API — 4096 символов ПОСЛЕ разбора разметки, так что считаем сырой текст
	chunks := splitText(body, 3700)
	for i, ch := range chunks {
		hdr := "<b>" + esc(title) + "</b>"
		if len(chunks) > 1 {
			hdr += fmt.Sprintf(" (%d/%d)", i+1, len(chunks))
		}
		b.deliverTo(b.cfg.ChatID, hdr+"\n<pre>"+esc(ch)+"</pre>", true)
	}
}

// deliverTo: при ошибке разметки — повтор простым текстом, при сетевой — в outbox.
func (b *Bot) deliverTo(chatID int64, text string, html bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := b.tg.SendMessage(ctx, chatID, text, html)
	if err == nil {
		return
	}
	var ae *APIError
	if html && errors.As(err, &ae) && ae.Code == 400 {
		if err = b.tg.SendMessage(ctx, chatID, stripTags(text), false); err == nil {
			return
		}
	}
	log.Printf("sendMessage: %v", err)
	// сеть или лимит — сохраняем в outbox; прочие ошибки API повтор не исправит
	if chatID == b.cfg.ChatID && (!errors.As(err, &ae) || ae.Code == 429) {
		b.enqueue(stripTags(text))
	}
}

func esc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func stripTags(s string) string {
	return strings.NewReplacer("<b>", "", "</b>", "", "<pre>", "", "</pre>", "", "<code>", "", "</code>", "",
		"&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(s)
}

var anchorRe = regexp.MustCompile(`<a href="([^"]*)">([^<]*)</a>`)

// htmlToPlain: <a href="X">T</a> -> "T: X", прочие теги убираются.
func htmlToPlain(s string) string {
	return stripTags(anchorRe.ReplaceAllString(s, "$2: $1"))
}

func splitText(s string, max int) []string {
	r := []rune(s)
	var out []string
	for len(r) > max {
		cut := max
		for i := max; i > max/2; i-- {
			if r[i] == '\n' {
				cut = i
				break
			}
		}
		out = append(out, string(r[:cut]))
		r = r[cut:]
		if len(r) > 0 && r[0] == '\n' {
			r = r[1:]
		}
	}
	if len(r) > 0 || len(out) == 0 {
		out = append(out, string(r))
	}
	return out
}

// ---- outbox: очередь уведомлений от других компонентов ----
// Производитель пишет файл *.txt.tmp и переименовывает в *.txt (атомарно);
// бот отправляет и удаляет. Переживает отсутствие сети и перезапуски.

func (b *Bot) enqueue(text string) {
	name := fmt.Sprintf("%019d-%d.txt", time.Now().UnixNano(), os.Getpid())
	if err := writeAtomic(filepath.Join(b.cfg.SpoolDir, name), []byte(text), 0o600); err != nil {
		log.Printf("outbox: %v", err)
	}
}

func (b *Bot) outboxCount() int {
	ents, _ := os.ReadDir(b.cfg.SpoolDir)
	n := 0
	for _, e := range ents {
		if !e.IsDir() && (strings.HasSuffix(e.Name(), ".txt") || strings.HasSuffix(e.Name(), ".html")) {
			n++
		}
	}
	return n
}

func (b *Bot) outboxLoop() {
	for {
		b.flushOutbox()
		time.Sleep(time.Second) // уведомления о входящих звонках должны приходить сразу
	}
}

func (b *Bot) flushOutbox() {
	if b.cfg.ChatID == 0 {
		return // в режиме настройки копим
	}
	ents, err := os.ReadDir(b.cfg.SpoolDir)
	if err != nil {
		return
	}
	sent := 0
	for _, e := range ents {
		isHTML := strings.HasSuffix(e.Name(), ".html")
		if e.IsDir() || !(isHTML || strings.HasSuffix(e.Name(), ".txt")) {
			continue
		}
		p := filepath.Join(b.cfg.SpoolDir, e.Name())
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if len(data) > 64<<10 {
			data = append(data[:64<<10], "\n…[обрезано]"...)
		}
		text := strings.TrimSpace(string(data))
		if text == "" {
			os.Remove(p)
			continue
		}
		if sent > 0 {
			time.Sleep(1100 * time.Millisecond) // лимит ~1 сообщение/с в чат
		}
		if isHTML {
			// *.html — короткое сообщение с разметкой (ссылки); если Telegram отверг разметку
			// (например, схему ссылки) — шлём простым текстом с адресами ссылок
			err = b.sendFast(text, true)
			var ae *APIError
			if errors.As(err, &ae) && ae.Code == 400 {
				log.Printf("outbox: %s: HTML отклонён (%v) — отправляю текстом", e.Name(), err)
				err = b.sendFast(htmlToPlain(text), false)
			}
		} else {
			for _, ch := range splitText(text, 3900) {
				if err = b.sendFast(ch, false); err != nil {
					break
				}
			}
		}
		if err != nil {
			var ae *APIError
			if errors.As(err, &ae) && ae.Code == 400 {
				failed := filepath.Join(b.cfg.SpoolDir, "failed")
				os.MkdirAll(failed, 0o700)
				os.Rename(p, filepath.Join(failed, e.Name()))
				log.Printf("outbox: %s отклонён (%v), перемещён в failed/", e.Name(), err)
				continue
			}
			log.Printf("outbox: %s: %v — повтор позже", e.Name(), err)
			return // сеть — попробуем позже, порядок сохраняем
		}
		os.Remove(p)
		sent++
	}
}

// sendFast: уведомления (в т.ч. о входящем звонке) должны уходить за секунды. Короткий таймаут,
// при сетевой ошибке — сбросить простаивающие соединения и сразу повторить через новое.
func (b *Bot) sendFast(text string, html bool) error {
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err = b.tg.SendMessage(ctx, b.cfg.ChatID, text, html)
		cancel()
		var ae *APIError
		if err == nil || errors.As(err, &ae) {
			return err // успех или ответ API (повтор не поможет)
		}
		b.tg.ResetConns()
	}
	return err
}

// ---- состояние ----

func (b *Bot) loadOffset() int64 {
	v, _ := strconv.ParseInt(readTrim(b.statePath("gwbot.offset")), 10, 64)
	return v
}

func (b *Bot) saveOffset() {
	if err := writeAtomic(b.statePath("gwbot.offset"), []byte(strconv.FormatInt(b.offset, 10)+"\n"), 0o600); err != nil {
		log.Printf("offset: %v", err)
	}
}

// ackNow подтверждает обработанные апдейты на сервере Telegram немедленно
// (обычно это происходит при следующем getUpdates) — нужно перед exit/reboot.
func (b *Bot) ackNow() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := b.tg.GetUpdates(ctx, b.offset, 0); err != nil {
		log.Printf("ack: %v", err)
	}
}

// touchAlive: mtime файла = время последнего успешного опроса (для watchdog).
func (b *Bot) touchAlive() {
	p := b.statePath("gwbot.alive")
	now := time.Now()
	if err := os.Chtimes(p, now, now); err != nil {
		os.WriteFile(p, nil, 0o600)
	}
}
