package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const apiHost = "api.telegram.org"

// TG — минимальный клиент Bot API.
//
// Особенности Android при GOOS=linux, CGO_ENABLED=0:
//   - нет /etc/resolv.conf, а системный резолвер (netd) доступен только через
//     bionic — поэтому свой список DNS-серверов и запасной IP API;
//   - корневые сертификаты читаем из /system/etc/security/cacerts сами.
type TG struct {
	token string
	base  string
	hc    *http.Client
}

type APIError struct {
	Code       int
	Desc       string
	RetryAfter int
}

func (e *APIError) Error() string { return fmt.Sprintf("telegram %d: %s", e.Code, e.Desc) }

type apiResp struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  *struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

type User struct {
	ID        int64  `json:"id"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
}

type Message struct {
	MessageID int64  `json:"message_id"`
	Date      int64  `json:"date"`
	Text      string `json:"text"`
	Chat      struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
	From     *User     `json:"from"`
	Document *Document `json:"document"`
	Caption  string    `json:"caption"`
}

type Document struct {
	FileID   string `json:"file_id"`
	FileName string `json:"file_name"`
	FileSize int64  `json:"file_size"`
}

type Update struct {
	UpdateID int64    `json:"update_id"`
	Message  *Message `json:"message"`
}

func newTG(cfg *Config) *TG {
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	res := net.DefaultResolver
	if len(cfg.DNS) > 0 {
		servers := cfg.DNS
		var rr uint32
		res = &net.Resolver{
			PreferGo: true,
			// адрес из (отсутствующего) resolv.conf игнорируем, перебираем свои серверы
			Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				i := atomic.AddUint32(&rr, 1)
				dd := net.Dialer{Timeout: 2 * time.Second}
				return dd.DialContext(ctx, network, servers[int(i)%len(servers)])
			},
		}
	}
	// Адреса api.telegram.org: свежие из DNS, иначе последние удачные, иначе api_ip.
	// DNS на мобильной сети иногда молчит — ждать его полный таймаут нельзя:
	// уведомление о входящем звонке должно прийти за секунды.
	var mu sync.Mutex
	var lastGood []string
	if cfg.APIIP != "" {
		lastGood = []string{cfg.APIIP}
	}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, _ := net.SplitHostPort(addr)
			if host != apiHost {
				return d.DialContext(ctx, network, addr)
			}
			lctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			ips, lerr := res.LookupHost(lctx, host)
			cancel()
			mu.Lock()
			if lerr == nil && len(ips) > 0 {
				lastGood = ips
			} else {
				ips = append([]string(nil), lastGood...)
			}
			mu.Unlock()
			var errs []string
			for _, ip := range ips {
				c, err := d.DialContext(ctx, network, net.JoinHostPort(ip, port))
				if err == nil {
					if lerr != nil {
						log.Printf("DNS %s: %v — подключился по сохранённому адресу %s", host, lerr, ip)
					}
					return c, nil
				}
				errs = append(errs, err.Error())
				if ctx.Err() != nil {
					break
				}
			}
			if lerr != nil {
				errs = append([]string{"DNS: " + lerr.Error()}, errs...)
			}
			return nil, fmt.Errorf("dial %s: %s", addr, strings.Join(errs, "; "))
		},
		TLSClientConfig:     &tls.Config{RootCAs: loadRoots(), MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 15 * time.Second,
		// мобильная сеть тихо рвёт простаивающие TCP: старое соединение лучше не переиспользовать
		IdleConnTimeout:     25 * time.Second,
		MaxIdleConnsPerHost: 2,
	}
	return &TG{
		token: cfg.Token,
		base:  "https://" + apiHost + "/bot" + cfg.Token + "/",
		hc:    &http.Client{Transport: tr},
	}
}

func loadRoots() *x509.CertPool {
	pool := x509.NewCertPool()
	n := 0
	for _, dir := range []string{"/apex/com.android.conscrypt/cacerts", "/system/etc/security/cacerts"} {
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if data, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil && pool.AppendCertsFromPEM(data) {
				n++
			}
		}
		if n > 0 {
			return pool
		}
	}
	if sp, err := x509.SystemCertPool(); err == nil {
		return sp
	}
	return pool
}

// scrub убирает токен из ошибок net/http (url.Error содержит полный URL).
func (t *TG) scrub(err error) error {
	return errors.New(strings.ReplaceAll(err.Error(), t.token, "<token>"))
}

func (t *TG) call(ctx context.Context, method string, params any, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+method, bytes.NewReader(body))
	if err != nil {
		return t.scrub(err)
	}
	req.Header.Set("Content-Type", "application/json")
	return t.do(req, out)
}

func (t *TG) do(req *http.Request, out any) error {
	resp, err := t.hc.Do(req)
	if err != nil {
		return t.scrub(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return t.scrub(err)
	}
	var r apiResp
	if err := json.Unmarshal(data, &r); err != nil {
		return fmt.Errorf("HTTP %d: не JSON: %v", resp.StatusCode, err)
	}
	if !r.OK {
		e := &APIError{Code: r.ErrorCode, Desc: r.Description}
		if r.Parameters != nil {
			e.RetryAfter = r.Parameters.RetryAfter
		}
		return e
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

func (t *TG) GetMe(ctx context.Context) (*User, error) {
	var u User
	return &u, t.call(ctx, "getMe", struct{}{}, &u)
}

func (t *TG) GetUpdates(ctx context.Context, offset int64, timeout int) ([]Update, error) {
	var ups []Update
	err := t.call(ctx, "getUpdates", map[string]any{
		"offset":          offset,
		"timeout":         timeout,
		"allowed_updates": []string{"message"},
	}, &ups)
	return ups, err
}

func (t *TG) DeleteWebhook(ctx context.Context) error {
	return t.call(ctx, "deleteWebhook", struct{}{}, nil)
}

// ResetConns закрывает простаивающие соединения (после сетевой ошибки — заново через новое).
func (t *TG) ResetConns() { t.hc.Transport.(*http.Transport).CloseIdleConnections() }

func (t *TG) SendMessage(ctx context.Context, chatID int64, text string, html bool) error {
	p := map[string]any{
		"chat_id":                  chatID,
		"text":                     text,
		"disable_web_page_preview": true,
	}
	if html {
		p["parse_mode"] = "HTML"
	}
	return t.call(ctx, "sendMessage", p, nil)
}

// DownloadFile скачивает присланный документ (Bot API отдаёт файлы до 20 МБ)
// во временный файл рядом с dst и атомарно переименовывает.
func (t *TG) DownloadFile(ctx context.Context, fileID, dst string) (int64, error) {
	var f struct {
		FilePath string `json:"file_path"`
	}
	if err := t.call(ctx, "getFile", map[string]any{"file_id": fileID}, &f); err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://"+apiHost+"/file/bot"+t.token+"/"+f.FilePath, nil)
	if err != nil {
		return 0, t.scrub(err)
	}
	resp, err := t.hc.Do(req)
	if err != nil {
		return 0, t.scrub(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("скачивание: HTTP %d", resp.StatusCode)
	}
	tmp := dst + ".part"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(resp.Body, 25<<20))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return 0, t.scrub(err)
	}
	return n, os.Rename(tmp, dst)
}

// SendDocument стримит файл multipart-ом, не загружая его в память целиком.
func (t *TG) SendDocument(ctx context.Context, chatID int64, path, caption string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	pr, pw := io.Pipe()
	defer pr.Close()
	mw := multipart.NewWriter(pw)
	go func() {
		defer f.Close()
		err := func() error {
			if err := mw.WriteField("chat_id", strconv.FormatInt(chatID, 10)); err != nil {
				return err
			}
			if caption != "" {
				if err := mw.WriteField("caption", caption); err != nil {
					return err
				}
			}
			fw, err := mw.CreateFormFile("document", filepath.Base(path))
			if err != nil {
				return err
			}
			if _, err := io.Copy(fw, f); err != nil {
				return err
			}
			return mw.Close()
		}()
		pw.CloseWithError(err)
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+"sendDocument", pr)
	if err != nil {
		return t.scrub(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return t.do(req, nil)
}
