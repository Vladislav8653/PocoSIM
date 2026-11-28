package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Клиент модуля ctrl_tcp baresip: netstring + JSON.
//   команда:  {"command":"accept","params":"","token":"7"}
//   ответ:    {"response":true,"ok":true,"data":"...","token":"7"}
//   событие:  {"event":true,"type":"CALL_INCOMING","id":"...","peeruri":"...",...}

type SipEvent struct {
	Type      string `json:"type"`
	Class     string `json:"class"`
	ID        string `json:"id"`
	PeerURI   string `json:"peeruri"`
	Direction string `json:"direction"`
	Param     string `json:"param"`
}

type sipResp struct {
	OK    bool   `json:"ok"`
	Data  string `json:"data"`
	Token string `json:"token"`
}

type Baresip struct {
	addr   string
	Events chan SipEvent

	mu      sync.Mutex
	conn    net.Conn
	waiters map[string]chan sipResp
	seq     atomic.Int64
}

func NewBaresip(addr string) *Baresip {
	return &Baresip{addr: addr, Events: make(chan SipEvent, 64), waiters: map[string]chan sipResp{}}
}

// Run держит соединение с baresip, переподключаясь; события пишет в Events.
func (b *Baresip) Run() {
	for {
		c, err := net.DialTimeout("tcp", b.addr, 3*time.Second)
		if err != nil {
			time.Sleep(2 * time.Second)
			continue
		}
		log.Printf("baresip: подключён к %s", b.addr)
		b.mu.Lock()
		b.conn = c
		b.mu.Unlock()
		b.Events <- SipEvent{Type: "GW_CONNECTED"}
		err = b.readLoop(bufio.NewReader(c))
		log.Printf("baresip: соединение потеряно: %v", err)
		b.mu.Lock()
		b.conn = nil
		for t, ch := range b.waiters {
			close(ch)
			delete(b.waiters, t)
		}
		b.mu.Unlock()
		c.Close()
		b.Events <- SipEvent{Type: "GW_DISCONNECTED"}
		time.Sleep(time.Second)
	}
}

func readNetstring(r *bufio.Reader) ([]byte, error) {
	head, err := r.ReadString(':')
	if err != nil {
		return nil, err
	}
	n, err := strconv.Atoi(head[:len(head)-1])
	if err != nil || n < 0 || n > 1<<20 {
		return nil, fmt.Errorf("плохая длина netstring %q", head)
	}
	buf := make([]byte, n+1)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	if buf[n] != ',' {
		return nil, errors.New("netstring без запятой")
	}
	return buf[:n], nil
}

func (b *Baresip) readLoop(r *bufio.Reader) error {
	for {
		msg, err := readNetstring(r)
		if err != nil {
			return err
		}
		var probe struct {
			Event    bool `json:"event"`
			Response bool `json:"response"`
		}
		if json.Unmarshal(msg, &probe) != nil {
			continue
		}
		switch {
		case probe.Response:
			var resp sipResp
			json.Unmarshal(msg, &resp)
			b.mu.Lock()
			ch := b.waiters[resp.Token]
			delete(b.waiters, resp.Token)
			b.mu.Unlock()
			if ch != nil {
				ch <- resp
			}
		case probe.Event:
			var ev SipEvent
			if json.Unmarshal(msg, &ev) == nil {
				b.Events <- ev
			}
		}
	}
}

// Cmd выполняет команду menu (dial, accept, hangup, callfind, callstat, ...).
func (b *Baresip) Cmd(command, params string) (string, error) {
	tok := strconv.FormatInt(b.seq.Add(1), 10)
	body, _ := json.Marshal(map[string]string{"command": command, "params": params, "token": tok})
	ch := make(chan sipResp, 1)
	b.mu.Lock()
	c := b.conn
	if c == nil {
		b.mu.Unlock()
		return "", errors.New("baresip не подключён")
	}
	b.waiters[tok] = ch
	_, err := fmt.Fprintf(c, "%d:%s,", len(body), body)
	b.mu.Unlock()
	if err != nil {
		return "", err
	}
	select {
	case resp, ok := <-ch:
		if !ok {
			return "", errors.New("соединение с baresip закрыто")
		}
		if !resp.OK {
			return resp.Data, fmt.Errorf("baresip %s: %s", command, resp.Data)
		}
		return resp.Data, nil
	case <-time.After(5 * time.Second):
		b.mu.Lock()
		delete(b.waiters, tok)
		b.mu.Unlock()
		return "", fmt.Errorf("baresip %s: нет ответа", command)
	}
}
