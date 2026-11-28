package main

import (
	"errors"
	"flag"
	"fmt"
	"html"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ---------------- конечный автомат ----------------
//
// Сценарий 1 (исходящий): SIP INVITE → OUT_DIALING (GSM набирается, SIP в Ringing)
//   → GSM ACTIVE → маршруты, accept SIP, звук ALSA → OUT_ACTIVE.
// Сценарий 2 (входящий): GSM RINGING → IN_RINGING (временный UA с номером звонящего
//   звонит на in_target, iPhone будится push) → iPhone ответил → IN_ANSWERING (принимаем GSM)
//   → GSM ACTIVE → маршруты, звук ALSA → IN_ACTIVE.
// Звук: по умолчанию у baresip «пустые» устройства (alsa,null), на PCM 27/0 переключаемся
// только когда голосовой вызов активен — иначе открытие PCM падает и baresip рвёт SIP.

type state int

const (
	stIdle        state = iota
	stOutDialing        // SIP держим в Ringing, GSM набирается
	stOutActive         // разговор (исходящий)
	stInRinging         // GSM звонит, звоним на iPhone
	stInAnswering       // iPhone ответил, принимаем GSM
	stInActive          // разговор (входящий)
)

func (s state) String() string {
	return [...]string{"IDLE", "OUT_DIALING", "OUT_ACTIVE", "IN_RINGING", "IN_ANSWERING", "IN_ACTIVE"}[s]
}

type Gateway struct {
	cfg *Config
	bs  *Baresip
	ph  *Phone

	st        state
	sipID     string
	number    string
	dialStart time.Time // начало набора (исх.) / звонка на iPhone (вх.)
	ansStart  time.Time
	ringStart time.Time // iPhone реально зазвонил (180 Ringing) — от него считаем in_ring_timeout
	sipAnswer bool      // iPhone ответил (CALL_ANSWERED) — дальнейший обрыв уже не «не ответил»
	ansRetry  bool
	gsmSeen   bool // GSM-вызов этого сценария уже виден в dumpsys
	routesOn  bool
	audioOn   bool
	tempAOR   string // временный UA для звонка на iPhone
	phone     PhoneState
	phoneOK   bool
	hangupTry int // повторы GSM-отбоя, если вызов не завершился
	ringNote  bool
	resetDone bool
}

func main() {
	cfgPath := flag.String("c", "/data/gw/current/gateway.conf", "конфиг")
	reset := flag.Bool("reset", false, "выключить маршруты шлюза и выйти")
	showVer := flag.Bool("version", false, "версия")
	flag.Parse()
	if *showVer {
		fmt.Println(version)
		return
	}
	log.SetFlags(log.LstdFlags)
	cfg, err := loadConfig(*cfgPath)
	if err != nil {
		log.Fatalf("config %s: %v", *cfgPath, err)
	}
	time.Local = time.FixedZone(fmt.Sprintf("UTC%+d", cfg.UTCOffset), cfg.UTCOffset*3600)
	g := &Gateway{cfg: cfg, bs: NewBaresip(cfg.Ctrl), ph: NewPhone(cfg)}
	if *reset {
		g.ph.RoutesOff()
		return
	}
	if cfg.SipHost == "" {
		out, _ := run(5*time.Second, "/data/gw/rescue/bin/tailscale", "--socket=/data/gw/run/tailscaled.sock", "ip", "-4")
		cfg.SipHost = strings.TrimSpace(firstLine(out))
		if cfg.SipHost == "" {
			cfg.SipHost = "poco-gw.invalid"
		}
	}
	switch cfg.HTTPListen {
	case "":
		cfg.HTTPListen = cfg.SipHost + ":8090"
	case "off":
		cfg.HTTPListen = ""
	}
	log.Printf("gatewayd %s старт: ctrl %s, SIM phone_id=%d, входящие -> %q", version, cfg.Ctrl, cfg.PhoneID, cfg.InTarget)
	if cfg.VibrateOff {
		// Poco — не телефон, а шлюз: без вибрации при соединении/отбое (MIUI)
		if out, err := run(5*time.Second, "settings", "put", "system", "button_connect_disconnect_vibrate", "0"); err != nil {
			log.Printf("vibrate_off: %v %s", err, out)
		}
	}
	go g.bs.Run()
	go g.ph.Run()
	go g.serveLinks()
	tick := time.NewTicker(time.Second)
	for {
		select {
		case ev := <-g.bs.Events:
			g.onSip(ev)
		case ps := <-g.ph.States:
			g.onPhone(ps)
		case <-tick.C:
			g.onTick()
		}
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func (g *Gateway) setState(s state, why string) {
	if g.st != s {
		log.Printf("состояние %s -> %s (%s)", g.st, s, why)
		g.st = s
	}
}

func (g *Gateway) incoming() bool {
	return g.st == stInRinging || g.st == stInAnswering || g.st == stInActive
}

// ================= SIP-события =================

func (g *Gateway) onSip(ev SipEvent) {
	switch ev.Type {
	case "GW_CONNECTED":
		g.audioNull() // устройства по умолчанию после (пере)запуска baresip
		return
	case "GW_DISCONNECTED":
		if g.st != stIdle {
			log.Print("baresip пропал во время вызова — завершаю GSM")
			g.gsmHangup()
			g.finish("baresip отключился")
		}
		return
	}
	log.Printf("sip: %s id=%s peer=%s %s", ev.Type, ev.ID, ev.PeerURI, ev.Param)

	switch ev.Type {
	case "CALL_INCOMING":
		g.onSipIncoming(ev)

	case "CALL_ANSWERED":
		if g.st == stInRinging && ev.ID == g.sipID {
			g.sipAnswer = true
		}

	case "CALL_RINGING":
		if g.st == stInRinging && ev.ID == g.sipID && g.ringStart.IsZero() {
			g.ringStart = time.Now()
			log.Printf("iPhone звонит (через %s после отправки)", time.Since(g.dialStart).Round(time.Second))
		}

	case "CALL_ESTABLISHED":
		if g.st == stInRinging && ev.ID == g.sipID {
			log.Printf("iPhone ответил — принимаю GSM от %s", g.number)
			g.ansStart, g.ansRetry = time.Now(), false
			if err := g.ph.Answer(); err != nil {
				log.Printf("GSM answer: %v", err)
			}
			g.setState(stInAnswering, "ответ на iPhone")
		}

	case "CALL_CLOSED":
		if ev.ID != g.sipID || g.st == stIdle {
			return
		}
		g.sipID = "" // SIP-нога уже закрыта
		switch g.st {
		case stInRinging:
			why := "iPhone не ответил"
			if g.sipAnswer {
				why = "звонок на iPhone сорвался после ответа"
			}
			log.Printf("%s (%s) — отклоняю GSM", why, ev.Param)
			g.missed(fmt.Sprintf("%s: %s", why, ev.Param))
			g.gsmHangup()
			g.finish("iPhone не ответил")
		default:
			log.Printf("SIP завершён (%s) — кладу GSM", ev.Param)
			g.gsmHangup()
			g.finish("SIP отбой")
		}
	}
}

func (g *Gateway) onSipIncoming(ev SipEvent) {
	if g.st != stIdle || (g.phoneOK && g.phone.CS != 0) {
		log.Printf("занято (%s, GSM cs=%d) — отклоняю %s", g.st, g.phone.CS, ev.ID)
		g.sipHangup(ev.ID)
		return
	}
	num, err := g.dialedNumber(ev.ID)
	if err == nil {
		err = g.allowed(num)
	}
	if err != nil {
		log.Printf("вызов %s отклонён: %v", ev.ID, err)
		g.sipHangup(ev.ID)
		return
	}
	log.Printf("исходящий на %s: набираю GSM", num)
	if err := g.ph.Dial(num); err != nil {
		log.Printf("набор не удался: %v", err)
		g.sipHangup(ev.ID)
		return
	}
	g.sipID, g.number, g.dialStart, g.gsmSeen = ev.ID, num, time.Now(), false
	g.ph.SetFast(true)
	g.setState(stOutDialing, "набор "+num)
}

// ================= GSM-состояние =================

func (g *Gateway) onPhone(ps PhoneState) {
	log.Printf("gsm: %s", ps)
	g.phone, g.phoneOK = ps, true
	if g.st == stIdle && ps.CS == 0 {
		g.ph.SetFast(false)
		g.hangupTry = 0
		g.ringNote = false
		if !g.resetDone {
			// при старте (в т.ч. после падения посреди вызова) — гарантированно нормальный микшер
			g.ph.RoutesOff()
			g.resetDone = true
		}
	}

	switch g.st {
	case stIdle:
		if ps.CS == 1 && !g.ringNote {
			g.ringNote = true
			g.onGsmRinging(ps)
		}

	case stOutDialing:
		if ps.CS == 2 || ps.Fg == 3 || ps.Fg == 4 {
			g.gsmSeen = true
			g.ph.SpeakerMute() // гудки набора не должны звучать из Poco
		}
		if ps.Fg == 1 {
			g.ph.SpeakerMute()
			g.routes(true)
			if err := g.sipAccept(g.sipID); err != nil {
				log.Printf("не удалось принять SIP: %v — кладу GSM", err)
				g.gsmHangup()
				g.finish("SIP accept не удался")
				return
			}
			g.audioReal()
			g.setState(stOutActive, "абонент ответил")
		} else if g.gsmSeen && (ps.CS == 0 || ps.Fg == 7) {
			log.Printf("GSM завершился до ответа (disc=%d)", ps.Disc)
			g.sipHangup(g.sipID)
			g.finish("GSM не ответил/занято")
		}

	case stInRinging:
		if ps.CS == 1 {
			g.ph.SpeakerMute() // рингтон не должен звучать из Poco
		} else if ps.CS == 0 {
			log.Print("звонящий положил трубку до ответа")
			g.missed("звонящий положил трубку")
			g.sipHangup(g.sipID)
			g.finish("GSM: звонящий сбросил")
		}

	case stInAnswering:
		if ps.Fg == 1 {
			g.ph.SpeakerMute()
			g.routes(true)
			g.audioReal()
			g.setState(stInActive, "GSM принят")
		} else if ps.CS == 0 {
			log.Print("звонящий положил трубку во время ответа")
			g.sipHangup(g.sipID)
			g.finish("GSM: звонящий сбросил")
		}

	case stOutActive, stInActive:
		if ps.CS == 0 || ps.Fg == 7 {
			log.Printf("GSM завершён (disc=%d) — кладу SIP", ps.Disc)
			g.sipHangup(g.sipID)
			g.finish("GSM отбой")
		}
	}
	// Сброс флага «входящий обработан» — и ПОСЛЕ переходов: если cs=0 пришло, пока мы были
	// в IN_RINGING, иначе флаг остался бы взведён и следующий входящий был бы проигнорирован.
	if g.st == stIdle && ps.CS == 0 {
		g.ringNote = false
	}
}

// onGsmRinging — сценарий 2: входящий на белорусский номер.
func (g *Gateway) onGsmRinging(ps PhoneState) {
	g.ph.SpeakerMute()
	num := ps.Num
	if g.cfg.InTarget == "" {
		log.Printf("входящий GSM от %s (in_target не задан)", orHidden(num))
		g.notify(fmt.Sprintf("📞 Входящий на белорусский номер от %s — переадресация выключена (in_target).", orHidden(num)))
		return
	}
	user := "anonymous"
	if numberRe.MatchString(num) {
		user = num
	}
	// Временный UA, у которого имя пользователя = номер звонящего: iPhone покажет номер
	// (и имя из контактов). Регистрации нет — только исходящий INVITE.
	aor := fmt.Sprintf("sip:%s@%s", user, g.cfg.SipHost)
	acct := fmt.Sprintf(`"%s" <%s>;regint=0;answermode=manual;audio_codecs=opus/48000/2,G722/16000/1,PCMA/8000/1,PCMU/8000/1`,
		orHidden(num), aor)
	dialPrm := g.cfg.InTarget
	if list, err := g.bs.Cmd("uanew", acct); err != nil {
		log.Printf("uanew: %v — звоню с основного аккаунта", err)
	} else {
		g.tempAOR = aor
		// baresip 1.1: dial выбирает аккаунт по индексу вторым словом («dial <uri> <N>»),
		// а uanew печатает список «N - <aor> ...»
		if idx := uaIndex(list, aor); idx >= 0 {
			dialPrm = fmt.Sprintf("%s %d", g.cfg.InTarget, idx)
		} else {
			log.Printf("индекс UA %s не найден — звоню с основного аккаунта", aor)
		}
	}
	out, err := g.bs.Cmd("dial", dialPrm)
	id := ""
	if m := callIDRe.FindStringSubmatch(out); m != nil {
		id = m[1]
	}
	if err != nil || id == "" {
		log.Printf("звонок на iPhone не удался: %v %q", err, out)
		g.missed("не удалось позвонить на iPhone")
		g.dropTempUA()
		return // GSM продолжает звонить — пусть звонящий попадёт в обычную логику оператора
	}
	g.sipID, g.number, g.dialStart, g.gsmSeen = id, num, time.Now(), true
	g.ringStart, g.sipAnswer = time.Time{}, false
	g.ph.SetFast(true)
	log.Printf("входящий от %s: звоню на %s (call %s)", orHidden(num), g.cfg.InTarget, id)
	// Telegram доставляет быстрее, чем push Linphone: открыв Linphone, ты сразу получишь звонок
	msg := fmt.Sprintf("📞 <b>Звонит %s</b> — вызываю iPhone.", html.EscapeString(orHidden(num)))
	if l := g.openLink(); l != "" {
		msg += fmt.Sprintf("\n<a href=\"%s\">Открыть Linphone</a> — звонок придёт сразу", l)
	}
	g.notifyHTML(msg)
	g.setState(stInRinging, "входящий от "+orHidden(num))
}

var callIDRe = regexp.MustCompile(`call id:\s*(\S+)`)

var uaLineRe = regexp.MustCompile(`(?m)^\s*(\d+) - (.*)$`)

// uaIndex ищет индекс UA с данным AOR в выводе списка аккаунтов baresip.
func uaIndex(list, aor string) int {
	for _, m := range uaLineRe.FindAllStringSubmatch(list, -1) {
		if strings.Contains(m[2], aor) {
			n := 0
			fmt.Sscanf(m[1], "%d", &n)
			return n
		}
	}
	return -1
}

func durSince(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return time.Since(t).Round(time.Second).String()
}

func orHidden(num string) string {
	if num == "" {
		return "скрытый номер"
	}
	return num
}

// ================= таймер =================

func (g *Gateway) onTick() {
	// HAL может снова включить усилители (смена маршрута) — держим их выключенными весь вызов
	if g.gsmSeen && g.st != stIdle && time.Now().Second()%2 == 0 {
		g.ph.SpeakerMute()
	}
	switch g.st {
	case stOutDialing:
		if time.Since(g.dialStart) > g.cfg.DialTimeout {
			log.Printf("набор дольше %s — сброс", g.cfg.DialTimeout)
			g.gsmHangup()
			g.sipHangup(g.sipID)
			g.finish("таймаут набора")
			return
		}
	case stInRinging:
		// in_ring_timeout — от начала звонка на iPhone (доставка push бывает долгой),
		// in_wait_max — общий предел с момента отправки
		ringing := !g.ringStart.IsZero() && time.Since(g.ringStart) > g.cfg.InRingTimeout
		if ringing || time.Since(g.dialStart) > g.cfg.InWaitMax {
			log.Printf("iPhone не ответил (звонил %s, всего %s) — отклоняю",
				durSince(g.ringStart), time.Since(g.dialStart).Round(time.Second))
			g.missed("нет ответа")
			g.sipHangup(g.sipID)
			g.gsmHangup()
			g.finish("таймаут ответа на iPhone")
			return
		}
	case stInAnswering:
		el := time.Since(g.ansStart)
		if el > 4*time.Second && !g.ansRetry {
			g.ansRetry = true
			log.Print("GSM не принят клавишей HEADSETHOOK — пробую KEYCODE_CALL")
			run(5*time.Second, "input", "keyevent", "KEYCODE_CALL")
		} else if el > 10*time.Second {
			log.Print("GSM так и не принят — завершаю")
			g.notify(fmt.Sprintf("⚠️ Не удалось принять входящий от %s на Poco.", orHidden(g.number)))
			g.sipHangup(g.sipID)
			g.gsmHangup()
			g.finish("GSM не принимается")
			return
		}
	}
	// после SIP-отбоя GSM иногда не кладётся с первого раза — повторяем
	if g.st == stIdle && g.phoneOK && g.phone.CS != 0 && g.hangupTry > 0 && g.hangupTry < 6 {
		if time.Now().Second()%3 == 0 {
			g.hangupTry++
			log.Printf("GSM ещё активен (cs=%d), повтор отбоя %d", g.phone.CS, g.hangupTry)
			g.ph.Hangup()
		}
	}
}

// ================= общие действия =================

func (g *Gateway) finish(why string) {
	g.audioNull()
	g.routes(false)
	g.dropTempUA()
	g.sipID, g.number, g.gsmSeen = "", "", false
	g.setState(stIdle, why)
}

func (g *Gateway) routes(on bool) {
	switch {
	case on && !g.routesOn:
		g.ph.RoutesOn()
		g.routesOn = true
	case !on && g.routesOn:
		g.ph.RoutesOff()
		g.routesOn = false
	}
}

// audioReal переключает звонок baresip на PCM 27/PCM 0 (голосовой вызов уже активен).
func (g *Gateway) audioReal() {
	if _, err := g.bs.Cmd("auplay", g.cfg.AudioPlay); err != nil {
		log.Printf("auplay %s: %v", g.cfg.AudioPlay, err)
	}
	if _, err := g.bs.Cmd("ausrc", g.cfg.AudioSrc); err != nil {
		log.Printf("ausrc %s: %v", g.cfg.AudioSrc, err)
	}
	g.audioOn = true
	log.Printf("звук: %s / %s", g.cfg.AudioPlay, g.cfg.AudioSrc)
}

// audioNull возвращает «пустые» устройства — и для следующих вызовов (меняет конфиг baresip).
func (g *Gateway) audioNull() {
	if g.cfg.AudioNull == "" {
		return
	}
	g.bs.Cmd("auplay", g.cfg.AudioNull)
	g.bs.Cmd("ausrc", g.cfg.AudioNull)
	g.audioOn = false
}

func (g *Gateway) dropTempUA() {
	if g.tempAOR == "" {
		return
	}
	if _, err := g.bs.Cmd("uadel", g.tempAOR); err != nil {
		log.Printf("uadel %s: %v", g.tempAOR, err)
	}
	g.tempAOR = ""
}

func (g *Gateway) missed(why string) {
	msg := fmt.Sprintf("📵 Пропущенный от <b>%s</b> (%s).", html.EscapeString(orHidden(g.number)), html.EscapeString(why))
	if l := g.callLink(g.number); l != "" {
		msg += fmt.Sprintf("\n<a href=\"%s\">Перезвонить через шлюз</a>", l)
	}
	g.notifyHTML(msg)
}

func (g *Gateway) gsmHangup() {
	if err := g.ph.Hangup(); err != nil {
		log.Printf("GSM hangup: %v", err)
	}
	g.hangupTry = 1
}

// ---- SIP-операции над конкретным вызовом (callfind делает его текущим) ----

func (g *Gateway) sipSelect(id string) error {
	if id == "" {
		return errors.New("нет id вызова")
	}
	_, err := g.bs.Cmd("callfind", id)
	return err
}

func (g *Gateway) sipAccept(id string) error {
	if err := g.sipSelect(id); err != nil {
		return err
	}
	_, err := g.bs.Cmd("accept", "")
	return err
}

func (g *Gateway) sipHangup(id string) {
	if id == "" {
		return
	}
	if err := g.sipSelect(id); err != nil {
		log.Printf("sip hangup %s: %v", id, err)
		return
	}
	if _, err := g.bs.Cmd("hangup", ""); err != nil {
		log.Printf("sip hangup %s: %v", id, err)
	}
}

var localURIRe = regexp.MustCompile(`local_uri:\s*<?sips?:([^@>;]+)@`)
var numberRe = regexp.MustCompile(`^\+?[0-9*#]{3,20}$`)

// dialedNumber: baresip 1.1 не кладёт Request-URI в событие, но показывает его в callstat.
func (g *Gateway) dialedNumber(id string) (string, error) {
	if err := g.sipSelect(id); err != nil {
		return "", err
	}
	out, err := g.bs.Cmd("callstat", "")
	if err != nil {
		return "", err
	}
	m := localURIRe.FindStringSubmatch(out)
	if m == nil {
		return "", errors.New("в callstat нет local_uri")
	}
	num := strings.NewReplacer("%2B", "+", "%2b", "+", "-", "", " ", "").Replace(m[1])
	if !numberRe.MatchString(num) {
		return "", fmt.Errorf("недопустимый номер %q", m[1])
	}
	return num, nil
}

func (g *Gateway) allowed(num string) error {
	for _, p := range g.cfg.AllowOut {
		if p == "*" || strings.HasPrefix(num, p) {
			return nil
		}
	}
	return fmt.Errorf("номер %s не входит в allow_out", num)
}

func (g *Gateway) notify(text string) { g.writeOutbox(text, ".txt") }

// notifyHTML — сообщение с разметкой (ссылки); бот отправит его с parse_mode=HTML.
func (g *Gateway) notifyHTML(text string) { g.writeOutbox(text, ".html") }

func (g *Gateway) writeOutbox(text, ext string) {
	name := fmt.Sprintf("%019d-%d%s", time.Now().UnixNano(), os.Getpid(), ext)
	p := filepath.Join(g.cfg.Outbox, name)
	if err := os.WriteFile(p+".tmp", []byte(text), 0o600); err == nil {
		os.Rename(p+".tmp", p)
	}
}
