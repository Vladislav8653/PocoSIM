package main

import "testing"

func TestParseRegistry(t *testing.T) {
	dump := `last known state:
  Phone Id=0
    mCallState=0
    mRingingCallState=0
    mForegroundCallState=0
  Phone Id=1
    mCallState=1
    mRingingCallState=5
    mForegroundCallState=0
    mBackgroundCallState=0
    mPreciseCallState=Ringing call state: 5, Foreground call state: 0
    mCallDisconnectCause=2
    mCallIncomingNumber=+375290000000
    mCallNetworkType=0
`
	st, err := parseRegistry(dump, 1)
	if err != nil || st.CS != 1 || st.Ring != 5 || st.Disc != 2 || st.Num != "+375290000000" {
		t.Fatalf("got %+v %v", st, err)
	}
	if _, err := parseRegistry(dump, 3); err == nil {
		t.Fatal("expected error for missing phone")
	}
}

func TestLocalURI(t *testing.T) {
	out := "===== Call debug (INCOMING) =====\n local_uri:  <sip:+375291234567@127.0.0.1:5060>\n peer_uri:   <sip:me@127.0.0.1:5070>\n"
	m := localURIRe.FindStringSubmatch(out)
	if m == nil || m[1] != "+375291234567" {
		t.Fatalf("got %v", m)
	}
	if !numberRe.MatchString("+375291234567") || numberRe.MatchString("gw") {
		t.Fatal("numberRe")
	}
}

func TestUAIndex(t *testing.T) {
	list := "Creating UA for x ...\n\n--- User Agents (3) ---\n0 - sip:gw@100.71.237.114:5060    OK\n1 - sip:vlad-poco@sip.linphone.org  OK\n2 - sip:+375291112233@100.71.237.114 \n"
	if i := uaIndex(list, "sip:+375291112233@100.71.237.114"); i != 2 {
		t.Fatalf("got %d", i)
	}
	if i := uaIndex(list, "sip:nobody@x"); i != -1 {
		t.Fatalf("got %d", i)
	}
}
