// smsd — SMS-шлюз: входящие SMS с SIM Poco пересылаются в отдельного Telegram-бота,
// а из бота можно отправить SMS (/sms <номер> <текст> или ответом на пересланное SMS).
// Заодно следит за SIM: пропала/появилась — сообщение в аварийный бот (через outbox).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var version = "0.1.0"

type Bot struct {
	cfg *Config
	tg  *TG
	loc *time.Location

	sendMu sync.Mutex // SMS отправляем по одному
}

func main() {
	conf := flag.String("c", "/data/gw/secrets/smsbot.conf", "конфиг")
	check := flag.Bool("check", false, "проверить конфиг и токен и выйти")
	sendTo := flag.String("send", "", "отправить SMS на номер (текст — остальные аргументы) и выйти")
	last := flag.Int("last", 0, "показать последние N SMS и выйти")
	flag.Parse()
	log.SetFlags(log.Ldate | log.Ltime)

	if *last > 0 || *sendTo != "" {
		cfg, err := loadConfig(*conf)
		if err != nil {
			cfg = defaultConfig() // для локальных команд токен не нужен
		}
		b := &Bot{cfg: cfg, loc: time.FixedZone("", cfg.UTCOffset*3600)}
		if *last > 0 {
			rows, err := querySMS("content://sms", "", fmt.Sprintf("_id DESC LIMIT %d", *last))
			if err != nil {
				log.Fatal(err)
			}
			for _, m := range rows {
				fmt.Printf("#%d %s type=%d %s: %q\n", m.ID, m.Date.In(b.loc).Format("02.01 15:04"), m.Type, m.Address, m.Body)
			}
			return
		}
		res, err := b.send(*sendTo, strings.Join(flag.Args(), " "))
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(res)
		return
	}

	cfg, err := loadConfig(*conf)
	if err != nil && !*check {
		// без бота SMS пересылать некуда, но следить за SIM всё равно полезно
		log.Printf("конфиг %s: %v — бот выключен, только наблюдение за SIM", *conf, err)
		b := &Bot{cfg: defaultConfig()}
		b.simLoop()
	}
	if err != nil {
		log.Fatalf("конфиг %s: %v", *conf, err)
	}
	for _, w := range cfg.warnings {
		log.Printf("предупреждение: %s", w)
	}
	b := &Bot{cfg: cfg, tg: newTG(cfg), loc: time.FixedZone("", cfg.UTCOffset*3600)}
	ctx := context.Background()
	if *check {
		me, err := b.tg.GetMe(ctx)
		if err != nil {
			log.Fatalf("getMe: %v", err)
		}
		fmt.Printf("ok: @%s, chat_id=%d\n", me.Username, cfg.ChatID)
		return
	}
	if cfg.ChatID == 0 {
		log.Print("chat_id не задан и не найден в конфиге аварийного бота — бот только отвечает chat_id")
	}
	log.Printf("smsd %s, слот SIM %d", version, cfg.SimSlot)
	_ = b.tg.DeleteWebhook(ctx)
	go b.simLoop()
	go b.inboxLoop()
	b.updatesLoop(ctx)
}

// ---- входящие SMS -> Telegram ----

func (b *Bot) lastPath() string { return filepath.Join(b.cfg.StateDir, "smsd.last") }

func (b *Bot) inboxLoop() {
	var last int64
	if data, err := os.ReadFile(b.lastPath()); err == nil {
		last, _ = strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	}
	for last == 0 {
		// первый запуск: старые SMS не пересылаем, начинаем с текущего конца
		id, err := maxID("content://sms/inbox")
		if err != nil {
			log.Printf("входящие: %v", err)
			time.Sleep(30 * time.Second)
			continue
		}
		last = id
		if last == 0 {
			last = -1 // ящик пуст — пересылать всё, что появится
		}
		b.saveLast(last)
	}
	stamp, forced := "", time.Now()
	for {
		// content query — это запуск Java (~0.5 с CPU): спрашиваем только при изменении базы,
		// и раз в минуту на всякий случай
		if s := dbStamp(); s != stamp || time.Since(forced) > time.Minute {
			stamp, forced = s, time.Now()
			rows, err := querySMS("content://sms/inbox", fmt.Sprintf("_id>%d", last), "_id ASC")
			if err != nil {
				log.Printf("входящие: %v", err)
			}
			for _, m := range rows {
				if err := b.forward(m); err != nil {
					log.Printf("SMS #%d: в Telegram не ушло: %v — повторю", m.ID, err)
					stamp = "" // повторить на следующем шаге
					time.Sleep(5 * time.Second)
					break
				}
				last = m.ID
				b.saveLast(last)
			}
		}
		time.Sleep(2 * time.Second)
	}
}

func (b *Bot) saveLast(id int64) {
	tmp := b.lastPath() + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.FormatInt(id, 10)+"\n"), 0o600); err == nil {
		os.Rename(tmp, b.lastPath())
	}
}

// Шапка пересланного SMS: «📩 <отправитель> · <время>». По ней же разбираем ответ.
const smsMark = "📩 "

func (b *Bot) forward(m SMS) error {
	if b.cfg.ChatID == 0 {
		return errors.New("chat_id не задан")
	}
	from := m.Address
	if from == "" {
		from = "неизвестный"
	}
	body := m.Body
	if r := []rune(body); len(r) > 3800 {
		body = string(r[:3800]) + "…"
	}
	text := fmt.Sprintf("%s<b>%s</b> · %s\n\n%s", smsMark, esc(from), m.Date.In(b.loc).Format("02.01 15:04"), esc(body))
	log.Printf("SMS #%d от %s (%d симв.)", m.ID, from, len([]rune(m.Body)))
	return b.say(text, true)
}

func (b *Bot) say(text string, html bool) error {
	var err error
	for i := 0; i < 3; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err = b.tg.SendMessage(ctx, b.cfg.ChatID, text, html)
		cancel()
		var ae *APIError
		if errors.As(err, &ae) {
			if ae.Code == 400 && html {
				return b.say(strings.NewReplacer("<b>", "", "</b>", "", "<code>", "", "</code>", "",
					"&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(text), false)
			}
			if ae.RetryAfter > 0 {
				time.Sleep(time.Duration(ae.RetryAfter) * time.Second)
				continue
			}
			return err
		}
		if err == nil {
			return nil
		}
		b.tg.ResetConns()
		time.Sleep(2 * time.Second)
	}
	return err
}

// ---- SIM ----

func (b *Bot) simLoop() {
	prev := ""
	for {
		st := simState(b.cfg.SimSlot)
		if st != prev {
			log.Printf("SIM (слот %d): %q -> %q", b.cfg.SimSlot, prev, st)
			switch {
			case simOK(st) && prev != "" && !simOK(prev):
				b.notifyRescue(fmt.Sprintf("📶 SIM снова в сети: %s", operator(b.cfg.SimSlot)))
			case !simOK(st) && (simOK(prev) || prev == ""):
				b.notifyRescue(fmt.Sprintf("⚠️ SIM недоступна (слот %d: %s) — звонки и SMS не работают", b.cfg.SimSlot+1, simWord(st)))
			}
			prev = st
		}
		time.Sleep(30 * time.Second)
	}
}

// simOK: READY — PIN пройден, LOADED — записи SIM прочитаны (рабочее состояние Android 11).
func simOK(st string) bool { return st == "READY" || st == "LOADED" }

func simWord(st string) string {
	switch st {
	case "READY", "LOADED":
		return "в сети"
	case "ABSENT":
		return "карта не обнаружена"
	case "PIN_REQUIRED":
		return "нужен PIN"
	case "PUK_REQUIRED":
		return "нужен PUK"
	case "NOT_READY", "":
		return "не готова"
	}
	return st
}

// notifyRescue — в очередь аварийного бота (тот же формат, что у gw notify).
func (b *Bot) notifyRescue(text string) {
	name := fmt.Sprintf("%019d-%d.txt", time.Now().UnixNano(), os.Getpid())
	p := filepath.Join(b.cfg.Outbox, name)
	if err := os.WriteFile(p+".tmp", []byte(text), 0o600); err == nil {
		os.Rename(p+".tmp", p)
	}
}

// ---- Telegram -> SMS ----

func (b *Bot) updatesLoop(ctx context.Context) {
	var offset int64
	for {
		cctx, cancel := context.WithTimeout(ctx, 70*time.Second)
		ups, err := b.tg.GetUpdates(cctx, offset, 50)
		cancel()
		if err != nil {
			var ae *APIError
			if errors.As(err, &ae) && ae.Code == 401 {
				log.Fatalf("токен отклонён: %v", err)
			}
			log.Printf("getUpdates: %v", err)
			b.tg.ResetConns()
			time.Sleep(5 * time.Second)
			continue
		}
		for _, u := range ups {
			offset = u.UpdateID + 1
			if u.Message != nil {
				b.handle(u.Message)
			}
		}
	}
}

const help = `Бот SMS шлюза Poco.

Входящие SMS приходят сюда сами.
Отправить:
  /sms +375291234567 текст
  или ответить (Reply) на пересланное SMS — уйдёт отправителю.
/last [N] — последние SMS (входящие и отправленные)
/status — состояние SIM`

func (b *Bot) handle(m *Message) {
	if m.Chat.ID != b.cfg.ChatID || b.cfg.ChatID == 0 {
		log.Printf("чужой чат %d", m.Chat.ID)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		b.tg.SendMessage(ctx, m.Chat.ID, fmt.Sprintf("Нет доступа. Ваш chat_id: %d", m.Chat.ID), false)
		cancel()
		return
	}
	text := strings.TrimSpace(m.Text)
	if age := time.Since(time.Unix(m.Date, 0)); age > b.cfg.MaxAge {
		if strings.HasPrefix(text, "/sms") || m.ReplyTo != nil {
			b.say(fmt.Sprintf("⏭ Пропущено (отправлено %s назад, телефон был офлайн): %s", age.Round(time.Minute), text), false)
		}
		return
	}
	cmd, arg, _ := strings.Cut(text, " ")
	cmd = strings.ToLower(strings.SplitN(cmd, "@", 2)[0])
	switch {
	case m.ReplyTo != nil && !strings.HasPrefix(text, "/"):
		to, ok := replyTarget(m.ReplyTo.Text)
		if !ok {
			b.say("Ответить можно только на пересланное SMS с номером (буквенным отправителям вроде банков SMS не отправить).", false)
			return
		}
		b.sendAndReport(to, text)
	case cmd == "/sms":
		to, body, _ := strings.Cut(strings.TrimSpace(arg), " ")
		if to == "" || strings.TrimSpace(body) == "" {
			b.say("Формат: /sms +375291234567 текст", false)
			return
		}
		b.sendAndReport(to, strings.TrimSpace(body))
	case cmd == "/last":
		n, _ := strconv.Atoi(strings.TrimSpace(arg))
		if n <= 0 || n > 30 {
			n = 5
		}
		b.cmdLast(n)
	case cmd == "/status":
		b.cmdStatus()
	default:
		b.say(help, false)
	}
}

// replyTarget достаёт номер из шапки пересланного SMS «📩 +375… · 30.11 04:12».
func replyTarget(s string) (string, bool) {
	if !strings.HasPrefix(s, smsMark) {
		return "", false
	}
	head, _, _ := strings.Cut(strings.TrimPrefix(s, smsMark), " · ")
	n := normNumber(head)
	return n, n != ""
}

func (b *Bot) sendAndReport(to, text string) {
	res, err := b.send(to, text)
	if err != nil {
		b.say("❌ "+err.Error(), false)
		return
	}
	b.say(res, false)
}

// send проверяет номер и SIM, отправляет и ждёт итог по записи в «Отправленных».
func (b *Bot) send(rawTo, text string) (string, error) {
	to := normNumber(rawTo)
	if to == "" {
		return "", fmt.Errorf("не номер: %q", rawTo)
	}
	if !allowed(to, b.cfg.AllowTo) {
		return "", fmt.Errorf("на %s отправка не разрешена (allow_to=%s)", to, strings.Join(b.cfg.AllowTo, ","))
	}
	parts, err := splitSMS(text)
	if err != nil {
		return "", err
	}
	b.sendMu.Lock()
	defer b.sendMu.Unlock()
	if st := simState(b.cfg.SimSlot); !simOK(st) {
		return "", fmt.Errorf("SIM недоступна: %s", simWord(st))
	}
	sub, err := subID(b.cfg.SimSlot)
	if err != nil {
		return "", err
	}
	before, err := maxID("content://sms")
	if err != nil {
		return "", err
	}
	log.Printf("отправка на %s: %d SMS, подписка %d", to, len(parts), sub)
	if err := sendSMS(sub, to, parts); err != nil {
		log.Printf("отправка на %s: %v", to, err)
		return "", err
	}
	what := fmt.Sprintf("на %s (%d SMS)", to, len(parts))
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(2 * time.Second)
		rows, err := querySMS("content://sms", fmt.Sprintf("_id>%d", before), "_id ASC")
		if err != nil {
			continue
		}
		for _, r := range rows {
			if !sameNumber(r.Address, to) {
				continue
			}
			switch r.Type {
			case 2:
				log.Printf("отправка на %s: отправлено (#%d)", to, r.ID)
				return "✅ Отправлено " + what, nil
			case 5:
				log.Printf("отправка на %s: ошибка (#%d)", to, r.ID)
				return "", fmt.Errorf("сеть не приняла SMS %s", what)
			}
		}
	}
	log.Printf("отправка на %s: итог не виден за 60 с", to)
	return "⚠️ Передано модему " + what + ", но подтверждения за минуту нет — проверьте /last", nil
}

// sameNumber: +375291234567 и 80291234567 — один номер (сравниваем последние 9 цифр).
func sameNumber(a, b string) bool {
	da, db := digits(a), digits(b)
	if len(da) < 9 || len(db) < 9 {
		return da == db
	}
	return da[len(da)-9:] == db[len(db)-9:]
}

func digits(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

func (b *Bot) cmdLast(n int) {
	rows, err := querySMS("content://sms", "", fmt.Sprintf("_id DESC LIMIT %d", n))
	if err != nil {
		b.say("❌ "+err.Error(), false)
		return
	}
	if len(rows) == 0 {
		b.say("SMS нет", false)
		return
	}
	var sb strings.Builder
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		dir := map[int]string{1: "📩", 2: "📤", 4: "⏳", 5: "❌", 6: "⏳"}[r.Type]
		if dir == "" {
			dir = "•"
		}
		body := []rune(r.Body)
		if len(body) > 300 {
			body = append(body[:300], '…')
		}
		fmt.Fprintf(&sb, "%s %s · %s\n%s\n\n", dir, r.Address, r.Date.In(b.loc).Format("02.01 15:04"), string(body))
	}
	b.say(strings.TrimSpace(sb.String()), false)
}

func (b *Bot) cmdStatus() {
	st := simState(b.cfg.SimSlot)
	s := fmt.Sprintf("smsd %s\nSIM (слот %d): %s", version, b.cfg.SimSlot+1, simWord(st))
	if op := operator(b.cfg.SimSlot); op != "" {
		s += "\nОператор: " + op
	}
	if sub, err := subID(b.cfg.SimSlot); err == nil {
		s += fmt.Sprintf("\nПодписка: %d", sub)
	}
	s += "\nОтправка разрешена на: " + strings.Join(b.cfg.AllowTo, ", ")
	b.say(s, false)
}
