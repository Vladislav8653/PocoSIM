package main

import (
	"fmt"
	"html"
	"log"
	"net"
	"net/http"
	"net/url"
	"time"
)

// Telegram на iOS открывает из сообщений только http(s)-ссылки, а Linphone — свои схемы.
// Поэтому gatewayd раздаёт на адресе Tailscale крошечные страницы-перенаправления:
//   /open      -> org.linphone:  (схема зарегистрирована, но ничего не делает — просто открывает Linphone;
//                 Linphone подключается к серверу и сразу получает ожидающий звонок, без медленного push)
//   /call?n=N  -> linphone-sip:N@<адрес шлюза>  (сразу звонит N через шлюз, сценарий 1)
// Сервер слушает только адрес Tailscale: доступен лишь твоим устройствам. Побочных эффектов нет.

func (g *Gateway) linkBase() string {
	if g.cfg.HTTPListen == "" {
		return ""
	}
	return "http://" + g.cfg.HTTPListen
}

func (g *Gateway) openLink() string {
	if b := g.linkBase(); b != "" {
		return b + "/open"
	}
	return ""
}

func (g *Gateway) callLink(num string) string {
	if b := g.linkBase(); b != "" && numberRe.MatchString(num) {
		return b + "/call?n=" + url.QueryEscape(num)
	}
	return ""
}

func (g *Gateway) serveLinks() {
	if g.cfg.HTTPListen == "" {
		return
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/open", func(w http.ResponseWriter, r *http.Request) {
		redirectPage(w, "org.linphone://open", "Открыть Linphone")
	})
	mux.HandleFunc("/call", func(w http.ResponseWriter, r *http.Request) {
		n := r.URL.Query().Get("n")
		if !numberRe.MatchString(n) {
			http.Error(w, "bad number", http.StatusBadRequest)
			return
		}
		redirectPage(w, fmt.Sprintf("linphone-sip:%s@%s", n, g.cfg.SipHost), "Позвонить "+n)
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	for {
		ln, err := net.Listen("tcp", g.cfg.HTTPListen)
		if err != nil {
			log.Printf("ссылки: listen %s: %v — повтор через 30 с", g.cfg.HTTPListen, err)
			time.Sleep(30 * time.Second)
			continue
		}
		log.Printf("ссылки для Telegram: http://%s/open, /call?n=…", g.cfg.HTTPListen)
		log.Printf("ссылки: %v", srv.Serve(ln))
		time.Sleep(5 * time.Second)
	}
}

// redirectPage: 302 на схему приложения + страница с кнопкой на случай, если браузер
// не выполнил перенаправление сам.
func redirectPage(w http.ResponseWriter, target, label string) {
	t := html.EscapeString(target)
	w.Header().Set("Location", target)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusFound)
	fmt.Fprintf(w, `<!doctype html><meta name="viewport" content="width=device-width">
<meta http-equiv="refresh" content="0;url=%s">
<body style="font:20px -apple-system,sans-serif;text-align:center;padding-top:30vh">
<a href="%s" style="padding:16px 28px;background:#ff5e00;color:#fff;border-radius:12px;text-decoration:none">%s</a>
<script>location.href=%q</script></body>`, t, t, html.EscapeString(label), target)
}
