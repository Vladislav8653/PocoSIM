// gatewayd — связывает SIP-звонки baresip (в Debian chroot) с GSM-вызовами Android.
//
// Сценарий 1 (звонок из Linphone): INVITE sip:<номер>@poco → baresip держит его в 180 Ringing →
// gatewayd узнаёт номер (callstat → local_uri), набирает по GSM (am start CALL) → на ACTIVE
// (precise fg=1) включает маршруты микшера и принимает SIP. Отбой с любой стороны завершает обе ноги.
//
// Сценарий 2 (входящий GSM): звонок на in_target (iPhone через sip.linphone.org, push) с номером
// звонящего в From → ответ на iPhone → приём GSM → маршруты. Подробно — fsm.go.
//
// Работает вне chroot как root: сам вызывает dumpsys/am/input/tinymix, с baresip говорит через ctrl_tcp.
//
//	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o gatewayd .
package main

import (
	"bufio"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"
)

var version = "1.5.0"

type Config struct {
	Ctrl          string
	PhoneID       int
	InjCtl        string
	CapCtl        string
	DecCtls       []string
	DecMute       string
	DecNormal     string
	AnswerKey     string
	DialComponent string
	SpkMuteCtls   []string // выключатели усилителей динамиков на время звонка через шлюз
	SpkMuteVal    string
	VibrateOff    bool   // MIUI: вибрация при соединении/отбое
	AudioPlay     string // настоящие устройства baresip (включаются, когда GSM активен)
	AudioSrc      string
	AudioNull     string        // «пустое» устройство по умолчанию: ответ на SIP не падает на открытии PCM
	InTarget      string        // сценарий 2: куда звонить при входящем GSM (пусто — только уведомлять)
	InRingTimeout time.Duration // сколько ждать ответа после того, как iPhone зазвонил
	InWaitMax     time.Duration // общий предел ожидания (включая доставку push)
	SipHost       string        // хост в From для звонков на iPhone (по умолчанию — адрес Tailscale)
	HTTPListen    string        // ссылки в уведомлениях Telegram (по умолчанию <адрес Tailscale>:8090; "off" — выкл.)
	DialTimeout   time.Duration
	PollFastMs    int
	PollIdleMs    int
	AllowOut      []string // префиксы номеров для исходящих; "*" — любые
	Outbox        string
	UTCOffset     int // часов; в Android нет zoneinfo для Go
}

func defaultConfig() *Config {
	c := &Config{
		Ctrl:          "127.0.0.1:4444",
		PhoneID:       1,
		InjCtl:        "Incall_Music_2 Audio Mixer MultiMedia9",
		CapCtl:        "MultiMedia1 Mixer VOC_REC_DL",
		DecMute:       "0",
		DecNormal:     "84",
		AnswerKey:     "KEYCODE_HEADSETHOOK",
		DialComponent: "com.android.server.telecom/.components.UserCallActivity",
		SpkMuteCtls:   []string{"TAS256X ASI Left Switch", "TAS256X ASI Right Switch"},
		SpkMuteVal:    "0",
		VibrateOff:    true,
		AudioPlay:     "alsa,plughw:0,27",
		AudioSrc:      "alsa,plughw:0,0",
		AudioNull:     "alsa,null",
		InRingTimeout: 35 * time.Second,
		InWaitMax:     75 * time.Second,
		DialTimeout:   90 * time.Second,
		PollFastMs:    300,
		PollIdleMs:    1000,
		AllowOut:      []string{"*"},
		Outbox:        "/data/gw/spool/outbox",
		UTCOffset:     3,
	}
	for i := 0; i < 8; i++ {
		c.DecCtls = append(c.DecCtls, fmt.Sprintf("TX_DEC%d Volume", i))
	}
	return c
}

func loadConfig(path string) (*Config, error) {
	c := defaultConfig()
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("строка %d: нет '='", n)
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		var e error
		switch k {
		case "ctrl":
			c.Ctrl = v
		case "phone_id":
			c.PhoneID, e = strconv.Atoi(v)
		case "inj_ctl":
			c.InjCtl = v
		case "cap_ctl":
			c.CapCtl = v
		case "dec_ctls":
			c.DecCtls = splitList(v)
		case "dec_mute":
			c.DecMute = v
		case "dec_normal":
			c.DecNormal = v
		case "answer_key":
			c.AnswerKey = v
		case "dial_component":
			c.DialComponent = v
		case "spk_mute_ctls":
			c.SpkMuteCtls = splitList(v)
		case "spk_mute_val":
			c.SpkMuteVal = v
		case "vibrate_off":
			c.VibrateOff = v == "1" || v == "true" || v == "yes"
		case "audio_play":
			c.AudioPlay = v
		case "audio_src":
			c.AudioSrc = v
		case "audio_null":
			c.AudioNull = v
		case "in_target":
			c.InTarget = v
		case "in_ring_timeout":
			var sec int
			sec, e = strconv.Atoi(v)
			c.InRingTimeout = time.Duration(sec) * time.Second
		case "in_wait_max":
			var sec int
			sec, e = strconv.Atoi(v)
			c.InWaitMax = time.Duration(sec) * time.Second
		case "sip_host":
			c.SipHost = v
		case "http_listen":
			c.HTTPListen = v
		case "dial_timeout":
			var s int
			s, e = strconv.Atoi(v)
			c.DialTimeout = time.Duration(s) * time.Second
		case "poll_fast_ms":
			c.PollFastMs, e = strconv.Atoi(v)
		case "poll_idle_ms":
			c.PollIdleMs, e = strconv.Atoi(v)
		case "allow_out":
			c.AllowOut = splitList(v)
		case "outbox":
			c.Outbox = v
		case "utc_offset":
			var h int
			h, e = strconv.Atoi(v)
			c.UTCOffset = h
		default:
			log.Printf("config: строка %d: неизвестный ключ %q", n, k)
		}
		if e != nil {
			return nil, fmt.Errorf("строка %d (%s): %v", n, k, e)
		}
	}
	return c, sc.Err()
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
