package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Всё общение с Android — через его же утилиты (content, service, dumpsys, getprop):
// без своего APK и без Java. Вывод — только через pipe (в файлы /data/gw
// системные процессы писать не могут, см. docs/findings.md).

// Базы SMS-провайдера: меняется mtime — пора перечитать входящие.
var smsDBFiles = []string{
	"/data/user_de/0/com.android.providers.telephony/databases/mmssms.db",
	"/data/user_de/0/com.android.providers.telephony/databases/mmssms.db-journal",
	"/data/user_de/0/com.android.providers.telephony/databases/mmssms.db-wal",
}

// ISms (framework.jar этой прошивки, MIUI 12.5 / Android 11), проверено dexdump:
//
//	5 sendTextForSubscriber(int subId, String pkg, String attributionTag, String dest,
//	    String scAddr, String text, PendingIntent sent, PendingIntent delivery,
//	    boolean persist, long messageId)
//	8 sendMultipartTextForSubscriber(…, List<String> parts, List<PendingIntent>,
//	    List<PendingIntent>, boolean persist, long messageId)
//
// null-строка и null-список в Parcel — int32 -1, null PendingIntent — int32 0.
const (
	trSendText      = "5"
	trSendMultipart = "8"
)

type SMS struct {
	ID      int64
	Address string
	Date    time.Time
	Type    int // 1 входящее, 2 отправлено, 4 исходящее (в очереди), 5 ошибка, 6 в очереди
	Body    string
}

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

func getprop(name string) string {
	out, _ := run(5*time.Second, "getprop", name)
	return strings.TrimSpace(out)
}

// slotField: свойства DSDS вида "ABSENT,READY" — значение для слота.
func slotField(v string, slot int) string {
	f := strings.Split(v, ",")
	if slot < len(f) {
		return strings.TrimSpace(f[slot])
	}
	return ""
}

func simState(slot int) string { return slotField(getprop("gsm.sim.state"), slot) }
func operator(slot int) string { return slotField(getprop("gsm.operator.alpha"), slot) }

var reSubSlot = regexp.MustCompile(`\{id=(\d+) .*?simSlotIndex=(-?\d+)`)

// subID — номер подписки активной SIM в слоте (меняется после замены SIM).
func subID(slot int) (int, error) {
	out, err := run(10*time.Second, "dumpsys", "isub")
	if err != nil {
		return 0, fmt.Errorf("dumpsys isub: %v", err)
	}
	return parseSubID(out, slot)
}

func parseSubID(out string, slot int) (int, error) {
	for _, m := range reSubSlot.FindAllStringSubmatch(out, -1) {
		if m[2] == strconv.Itoa(slot) {
			return strconv.Atoi(m[1])
		}
	}
	return 0, fmt.Errorf("нет активной SIM в слоте %d", slot)
}

func dbStamp() string {
	var sb strings.Builder
	for _, p := range smsDBFiles {
		if st, err := os.Stat(p); err == nil {
			fmt.Fprintf(&sb, "%d:%d;", st.ModTime().UnixNano(), st.Size())
		}
	}
	return sb.String()
}

// querySMS: content query по content://sms (+ /inbox и т. п.), тело — последним столбцом,
// потому что оно может содержать переводы строк и запятые.
func querySMS(uri, where, sort string) ([]SMS, error) {
	args := []string{"query", "--uri", uri, "--projection", "_id:address:date:type:body"}
	if where != "" {
		args = append(args, "--where", where)
	}
	if sort != "" {
		args = append(args, "--sort", sort)
	}
	out, err := run(20*time.Second, "content", args...)
	if err != nil {
		return nil, fmt.Errorf("content query: %v: %s", err, firstLine(out))
	}
	return parseRows(out)
}

var reRow = regexp.MustCompile(`^Row: \d+ _id=(\d+), address=(.*?), date=(-?\d+), type=(\d+), body=(.*)$`)

func parseRows(out string) ([]SMS, error) {
	var res []SMS
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if m := reRow.FindStringSubmatch(line); m != nil {
			id, _ := strconv.ParseInt(m[1], 10, 64)
			ms, _ := strconv.ParseInt(m[3], 10, 64)
			t, _ := strconv.Atoi(m[4])
			addr := m[2]
			if addr == "NULL" {
				addr = ""
			}
			body := m[5]
			if body == "NULL" {
				body = ""
			}
			res = append(res, SMS{ID: id, Address: addr, Date: time.UnixMilli(ms), Type: t, Body: body})
			continue
		}
		switch {
		case len(res) > 0:
			res[len(res)-1].Body += "\n" + line // продолжение многострочного текста
		case strings.TrimSpace(line) == "", line == "No result found.":
		default:
			return nil, fmt.Errorf("content query: %s", line)
		}
	}
	return res, nil
}

func maxID(uri string) (int64, error) {
	rows, err := querySMS(uri, "", "_id DESC LIMIT 1")
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	return rows[0].ID, nil
}

// sendSMS отправляет текст (длинный — склеиваемым многочастным SMS) через ISms.
// persist=1: сообщение попадает в «Отправленные», по его type потом виден итог.
func sendSMS(sub int, to string, parts []string) error {
	args := []string{"call", "isms"}
	if len(parts) == 1 {
		args = append(args, trSendText, "i32", strconv.Itoa(sub), "s16", "com.android.shell",
			"i32", "-1", "s16", to, "i32", "-1", "s16", parts[0], "i32", "0", "i32", "0", "i32", "1", "i64", "0")
	} else {
		args = append(args, trSendMultipart, "i32", strconv.Itoa(sub), "s16", "com.android.shell",
			"i32", "-1", "s16", to, "i32", "-1", "i32", strconv.Itoa(len(parts)))
		for _, p := range parts {
			args = append(args, "s16", p)
		}
		args = append(args, "i32", "-1", "i32", "-1", "i32", "1", "i64", "0")
	}
	out, err := run(20*time.Second, "service", args...)
	if err != nil {
		return fmt.Errorf("service call: %v: %s", err, firstLine(out))
	}
	return parcelErr(out)
}

// parcelErr: «Result: Parcel(00000000 …)» — успех; иначе первое слово — код исключения.
func parcelErr(out string) error {
	i := strings.Index(out, "Parcel(")
	if i < 0 {
		return fmt.Errorf("неожиданный ответ: %s", firstLine(out))
	}
	rest := strings.TrimSpace(out[i+7:])
	rest = strings.TrimSpace(strings.TrimPrefix(rest, "0x00000000:")) // длинный ответ — построчный дамп
	if strings.HasPrefix(rest, "00000000") {
		return nil
	}
	return fmt.Errorf("исключение ISms: %s", strings.Join(strings.Fields(out), " "))
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}
