package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRedirectPage(t *testing.T) {
	g := &Gateway{cfg: &Config{SipHost: "100.71.237.114", HTTPListen: "100.71.237.114:8090"}}
	if g.callLink("+375291112233") != "http://100.71.237.114:8090/call?n=%2B375291112233" {
		t.Fatal(g.callLink("+375291112233"))
	}
	if g.callLink("evil\"><script>") != "" {
		t.Fatal("bad number must give no link")
	}
	rec := httptest.NewRecorder()
	redirectPage(rec, "org.linphone://open", "Открыть")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "org.linphone://open" {
		t.Fatalf("got %d %q", rec.Code, rec.Header().Get("Location"))
	}
}
