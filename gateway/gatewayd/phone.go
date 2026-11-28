package main

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// Состояние вызова одной SIM из `dumpsys telephony.registry` (блок "Phone Id=N").
// cs: 0 IDLE, 1 RINGING, 2 OFFHOOK.  fg/ring (precise): 0 IDLE, 1 ACTIVE, 3 DIALING,
// 4 ALERTING, 5 INCOMING, 7 DISCONNECTED, 8 DISCONNECTING.
type PhoneState struct {
	CS, Ring, Fg, Disc int
	Num                string
}

func (s PhoneState) String() string {
	return fmt.Sprintf("cs=%d ring=%d fg=%d disc=%d num=%q", s.CS, s.Ring, s.Fg, s.Disc, s.Num)
}

type Phone struct {
	cfg    *Config
	States chan PhoneState
	fast   atomic.Bool
}

func NewPhone(cfg *Config) *Phone { return &Phone{cfg: cfg, States: make(chan PhoneState, 16)} }

// SetFast: во время вызова опрашиваем чаще.
func (p *Phone) SetFast(v bool) { p.fast.Store(v) }

func (p *Phone) Run() {
	var last PhoneState
	first := true
	for {
		st, err := p.read()
		if err != nil {
			log.Printf("phone: %v", err)
		} else if first || st != last {
			first, last = false, st
			p.States <- st
		}
		if p.fast.Load() {
			time.Sleep(time.Duration(p.cfg.PollFastMs) * time.Millisecond)
		} else {
			time.Sleep(time.Duration(p.cfg.PollIdleMs) * time.Millisecond)
		}
	}
}

func (p *Phone) read() (PhoneState, error) {
	out, err := run(4*time.Second, "dumpsys", "telephony.registry")
	if err != nil {
		return PhoneState{}, fmt.Errorf("dumpsys: %v", err)
	}
	return parseRegistry(out, p.cfg.PhoneID)
}

func parseRegistry(out string, phoneID int) (PhoneState, error) {
	st := PhoneState{CS: -1}
	cur := -1
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if v, ok := strings.CutPrefix(line, "Phone Id="); ok {
			cur, _ = strconv.Atoi(v)
			continue
		}
		if cur != phoneID {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		n, _ := strconv.Atoi(v)
		switch k {
		case "mCallState":
			st.CS = n
		case "mRingingCallState":
			st.Ring = n
		case "mForegroundCallState":
			st.Fg = n
		case "mCallDisconnectCause":
			st.Disc = n
		case "mCallIncomingNumber":
			st.Num = v
		}
	}
	if st.CS < 0 {
		return st, fmt.Errorf("в dumpsys нет блока Phone Id=%d", phoneID)
	}
	return st, nil
}

// ---- действия ----

func (p *Phone) Dial(number string) error {
	// Компонент указываем явно: иначе при нескольких обработчиках CALL (например, Viber)
	// Android показывает окно выбора приложения и звонок не начинается.
	args := []string{"start", "-a", "android.intent.action.CALL", "-d", "tel:" + url.PathEscape(number)}
	if p.cfg.DialComponent != "" {
		args = append(args, "-n", p.cfg.DialComponent)
	}
	out, err := run(10*time.Second, "am", args...)
	if err == nil && strings.Contains(out, "Error") {
		err = fmt.Errorf("am: %s", strings.TrimSpace(out))
	}
	return err
}

func (p *Phone) Hangup() error {
	_, err := run(5*time.Second, "input", "keyevent", "KEYCODE_ENDCALL")
	return err
}

func (p *Phone) Answer() error {
	_, err := run(5*time.Second, "input", "keyevent", p.cfg.AnswerKey)
	return err
}

// ---- микшер ----

func (p *Phone) mixer(ctl, val string) {
	if out, err := run(5*time.Second, "tinymix", "-D", "0", ctl, val); err != nil {
		log.Printf("tinymix %q %s: %v %s", ctl, val, err, strings.TrimSpace(out))
	}
}

// RoutesOn: подача звука в звонок, захват голоса собеседника, заглушение микрофона Poco.
func (p *Phone) RoutesOn() {
	for _, c := range p.cfg.DecCtls {
		p.mixer(c, p.cfg.DecMute)
	}
	p.mixer(p.cfg.InjCtl, "1")
	p.mixer(p.cfg.CapCtl, "1")
	log.Print("маршруты шлюза ВКЛ")
}

// SpeakerMute выключает усилители динамиков (TAS256x). Обратно не включаем: HAL сам
// выключит их в конце вызова и включит в начале следующего (его кэш audio_route
// по-прежнему считает их включёнными), так что обычные звонки не пострадают.
func (p *Phone) SpeakerMute() {
	for _, c := range p.cfg.SpkMuteCtls {
		p.mixer(c, p.cfg.SpkMuteVal)
	}
}

func (p *Phone) RoutesOff() {
	p.mixer(p.cfg.CapCtl, "0")
	p.mixer(p.cfg.InjCtl, "0")
	for _, c := range p.cfg.DecCtls {
		p.mixer(c, p.cfg.DecNormal)
	}
	log.Print("маршруты шлюза ВЫКЛ")
}

// run: команда с таймаутом, вывод через pipe (в файлы /data/gw system_server писать не может).
func run(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("таймаут %s", timeout)
	}
	return string(out), err
}
