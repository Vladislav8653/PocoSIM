// gwsshd — минимальный SSH-сервер rescue-слоя: второй аварийный канал рядом с gwbot.
//
// Статический бинарник (CGO_ENABLED=0), не зависит от Termux и chroot.
// Только аутентификация по ключам (authorized_keys перечитывается при каждом входе),
// любой логин = root. Поддерживает: shell и exec (с PTY и без), SFTP (на нём
// работают современные scp/sftp), проброс портов ssh -L (direct-tcpip).
//
//	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o gwsshd .
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

var version = "0.1.0"

var (
	shellPath string
	homeDir   string
)

func main() {
	listen := flag.String("listen", ":2222", "адрес:порт")
	dir := flag.String("dir", "/data/gw/rescue/ssh", "каталог с host-ключом и authorized_keys")
	flag.StringVar(&shellPath, "shell", "/system/bin/sh", "оболочка")
	flag.StringVar(&homeDir, "home", "/data/gw", "рабочий каталог сессий")
	showVer := flag.Bool("version", false, "напечатать версию")
	flag.Parse()
	if *showVer {
		fmt.Println(version)
		return
	}
	log.SetFlags(log.LstdFlags)

	if err := os.MkdirAll(*dir, 0o700); err != nil {
		log.Fatal(err)
	}
	signer, err := hostKey(filepath.Join(*dir, "ssh_host_ed25519_key"))
	if err != nil {
		log.Fatalf("host key: %v", err)
	}
	authFile := filepath.Join(*dir, "authorized_keys")
	cfg := &ssh.ServerConfig{
		ServerVersion: "SSH-2.0-gwsshd_" + version,
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if authorized(authFile, key) {
				return &ssh.Permissions{Extensions: map[string]string{"fp": ssh.FingerprintSHA256(key)}}, nil
			}
			return nil, fmt.Errorf("ключ %s не в authorized_keys", ssh.FingerprintSHA256(key))
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatalf("listen %s: %v", *listen, err)
	}
	log.Printf("gwsshd %s слушает %s, host key %s", version, *listen, ssh.FingerprintSHA256(signer.PublicKey()))
	for {
		nc, err := ln.Accept()
		if err != nil {
			log.Printf("accept: %v", err)
			time.Sleep(200 * time.Millisecond)
			continue
		}
		go handleConn(nc, cfg)
	}
}

func hostKey(path string) (ssh.Signer, error) {
	if data, err := os.ReadFile(path); err == nil {
		return ssh.ParsePrivateKey(data)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(priv, "gwsshd")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		return nil, err
	}
	log.Printf("создан host key %s", path)
	return ssh.NewSignerFromKey(priv)
}

func authorized(path string, key ssh.PublicKey) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	want := key.Marshal()
	for len(data) > 0 {
		k, _, _, rest, err := ssh.ParseAuthorizedKey(data)
		if err != nil {
			return false
		}
		if bytes.Equal(k.Marshal(), want) {
			return true
		}
		data = rest
	}
	return false
}

func handleConn(nc net.Conn, cfg *ssh.ServerConfig) {
	nc.SetDeadline(time.Now().Add(30 * time.Second))
	sc, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		log.Printf("%s: handshake: %v", nc.RemoteAddr(), err)
		nc.Close()
		return
	}
	nc.SetDeadline(time.Time{})
	log.Printf("вход %q с %s, ключ %s", sc.User(), sc.RemoteAddr(), sc.Permissions.Extensions["fp"])
	go keepalive(sc)
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		switch nch.ChannelType() {
		case "session":
			go handleSession(nch)
		case "direct-tcpip":
			go handleDirectTCPIP(nch)
		default:
			nch.Reject(ssh.UnknownChannelType, "не поддерживается")
		}
	}
	log.Printf("выход %s", sc.RemoteAddr())
}

// keepalive рвёт соединение, если клиент пропал (смена сети, сон) — иначе висят сессии.
func keepalive(sc *ssh.ServerConn) {
	for {
		time.Sleep(30 * time.Second)
		done := make(chan error, 1)
		go func() { _, _, err := sc.SendRequest("keepalive@openssh.com", true, nil); done <- err }()
		select {
		case err := <-done:
			if err != nil {
				return
			}
		case <-time.After(60 * time.Second):
			log.Printf("%s: нет ответа на keepalive, закрываю", sc.RemoteAddr())
			sc.Close()
			return
		}
	}
}

func handleDirectTCPIP(nch ssh.NewChannel) {
	var p struct {
		Host     string
		Port     uint32
		OrigHost string
		OrigPort uint32
	}
	if err := ssh.Unmarshal(nch.ExtraData(), &p); err != nil {
		nch.Reject(ssh.ConnectionFailed, "bad payload")
		return
	}
	dst, err := net.DialTimeout("tcp", net.JoinHostPort(p.Host, strconv.Itoa(int(p.Port))), 10*time.Second)
	if err != nil {
		nch.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := nch.Accept()
	if err != nil {
		dst.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	go func() { io.Copy(dst, ch); dst.(*net.TCPConn).CloseWrite() }()
	io.Copy(ch, dst)
	ch.Close()
	dst.Close()
}

type session struct {
	ch      ssh.Channel
	env     []string
	term    string
	usePty  bool
	mu      sync.Mutex
	ptmx    *os.File
	size    pty.Winsize
	started bool
}

func handleSession(nch ssh.NewChannel) {
	ch, reqs, err := nch.Accept()
	if err != nil {
		return
	}
	s := &session{ch: ch, size: pty.Winsize{Rows: 24, Cols: 80}}
	for req := range reqs {
		ok := false
		switch req.Type {
		case "env":
			var kv struct{ Name, Value string }
			if ssh.Unmarshal(req.Payload, &kv) == nil && (kv.Name == "LANG" || strings.HasPrefix(kv.Name, "LC_")) {
				s.env = append(s.env, kv.Name+"="+kv.Value)
				ok = true
			}
		case "pty-req":
			var p struct {
				Term          string
				Cols, Rows    uint32
				Width, Height uint32
				Modes         string
			}
			if ssh.Unmarshal(req.Payload, &p) == nil {
				s.usePty, s.term = true, p.Term
				s.resize(p.Cols, p.Rows)
				ok = true
			}
		case "window-change":
			var p struct{ Cols, Rows, Width, Height uint32 }
			if ssh.Unmarshal(req.Payload, &p) == nil {
				s.resize(p.Cols, p.Rows)
				ok = true
			}
		case "shell", "exec":
			cmd := ""
			if req.Type == "exec" {
				var p struct{ Command string }
				if ssh.Unmarshal(req.Payload, &p) != nil {
					break
				}
				cmd = p.Command
			}
			if s.start() {
				ok = true
				go s.run(cmd)
			}
		case "subsystem":
			var p struct{ Name string }
			if ssh.Unmarshal(req.Payload, &p) == nil && p.Name == "sftp" && s.start() {
				ok = true
				go s.sftp()
			}
		}
		if req.WantReply {
			req.Reply(ok, nil)
		}
	}
}

func (s *session) start() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return false
	}
	s.started = true
	return true
}

func (s *session) resize(cols, rows uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cols > 0 && rows > 0 && cols < 10000 && rows < 10000 {
		s.size = pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}
	}
	if s.ptmx != nil {
		pty.Setsize(s.ptmx, &s.size)
	}
}

// sessionEnv: окружение init/Magisk наследуем целиком — без BOOTCLASSPATH,
// ANDROID_ROOT и т.п. не работают am, cmd, settings, svc.
func (s *session) sessionEnv() []string {
	over := map[string]string{
		"PATH":    "/system/bin:/system/xbin:/vendor/bin:/data/gw/rescue:/data/gw/rescue/bin:" + os.Getenv("PATH"),
		"HOME":    homeDir,
		"USER":    "root",
		"LOGNAME": "root",
		"SHELL":   shellPath,
		"TMPDIR":  "/data/local/tmp",
	}
	if s.term != "" {
		over["TERM"] = s.term
	}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if _, skip := over[k]; !skip {
			env = append(env, kv)
		}
	}
	for k, v := range over {
		env = append(env, k+"="+v)
	}
	return append(env, s.env...)
}

func (s *session) run(command string) {
	var c *exec.Cmd
	if command == "" {
		c = exec.Command(shellPath, "-l")
	} else {
		c = exec.Command(shellPath, "-c", command)
	}
	c.Dir = homeDir
	c.Env = s.sessionEnv()

	var err error
	if s.usePty {
		s.mu.Lock()
		size := s.size
		s.mu.Unlock()
		var ptmx *os.File
		ptmx, err = pty.StartWithSize(c, &size)
		if err == nil {
			s.mu.Lock()
			s.ptmx = ptmx
			s.mu.Unlock()
			go io.Copy(ptmx, s.ch)
			io.Copy(s.ch, ptmx) // до EIO, когда процесс закроет терминал
			err = c.Wait()
			ptmx.Close()
		}
	} else {
		c.Stdout = s.ch
		c.Stderr = s.ch.Stderr()
		var stdin io.WriteCloser
		if stdin, err = c.StdinPipe(); err == nil {
			if err = c.Start(); err == nil {
				go func() { io.Copy(stdin, s.ch); stdin.Close() }()
				err = c.Wait()
			}
		}
	}
	code := exitCode(err)
	if code == 255 && err != nil {
		fmt.Fprintf(s.ch.Stderr(), "gwsshd: %v\n", err)
	}
	s.ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(code)}))
	s.ch.Close()
}

func (s *session) sftp() {
	srv, err := sftp.NewServer(s.ch, sftp.WithServerWorkingDirectory(homeDir))
	if err != nil {
		log.Printf("sftp: %v", err)
		s.ch.Close()
		return
	}
	if err := srv.Serve(); err != nil && !errors.Is(err, io.EOF) {
		log.Printf("sftp: %v", err)
	}
	// exit-status — до srv.Close(): он закрывает канал, и scp без статуса вернул бы 1
	s.ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
	srv.Close()
	s.ch.Close()
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok {
			if ws.Signaled() {
				return 128 + int(ws.Signal())
			}
			return ws.ExitStatus()
		}
	}
	return 255
}
