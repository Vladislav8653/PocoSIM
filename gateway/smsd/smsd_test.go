package main

import (
	"strings"
	"testing"
)

func TestParseRows(t *testing.T) {
	out := "Row: 0 _id=343, address=Priorbank, date=1785344307770, type=1, body=Summa 50.00 BYN, M-code\n" +
		"Row: 1 _id=344, address=+375290000000, date=1785344307771, type=2, body=первая строка\nвторая, date=1, type=3\n" +
		"Row: 2 _id=345, address=NULL, date=1, type=5, body=NULL\n"
	rows, err := parseRows(out)
	if err != nil || len(rows) != 3 {
		t.Fatalf("%v %d", err, len(rows))
	}
	if rows[0].Address != "Priorbank" || rows[0].Body != "Summa 50.00 BYN, M-code" {
		t.Fatalf("%+v", rows[0])
	}
	if rows[1].Body != "первая строка\nвторая, date=1, type=3" || rows[1].Type != 2 {
		t.Fatalf("%+v", rows[1])
	}
	if rows[2].Address != "" || rows[2].Body != "" {
		t.Fatalf("%+v", rows[2])
	}
	if r, err := parseRows("No result found.\n"); err != nil || len(r) != 0 {
		t.Fatal(r, err)
	}
	if _, err := parseRows("Error while accessing provider:sms\n"); err == nil {
		t.Fatal("ожидалась ошибка")
	}
}

func TestSubID(t *testing.T) {
	out := `  {id=1 iccId=8937 simSlotIndex=-1 carrierId=569 displayName=MTS.BY}
  {id=4 iccId=8937 simSlotIndex=1 carrierId=569 displayName=MTS BY}`
	if n, err := parseSubID(out, 1); err != nil || n != 4 {
		t.Fatal(n, err)
	}
	if _, err := parseSubID(out, 0); err == nil {
		t.Fatal("слот 0 пуст")
	}
}

func TestSplit(t *testing.T) {
	p, _ := splitSMS("тест шлюза отправки sms")
	if len(p) != 1 {
		t.Fatal(p)
	}
	p, _ = splitSMS(strings.Repeat("a", 160))
	if len(p) != 1 {
		t.Fatal(len(p))
	}
	p, _ = splitSMS(strings.Repeat("a", 161))
	if len(p) != 2 || len(p[0]) != 153 {
		t.Fatal(len(p))
	}
	p, _ = splitSMS(strings.Repeat("я", 71))
	if len(p) != 2 || len([]rune(p[0])) != 67 {
		t.Fatal(len(p))
	}
	p, _ = splitSMS(strings.Repeat("{", 80)) // расширенные символы GSM — по 2 септета
	if len(p) != 1 {
		t.Fatal(len(p))
	}
	if _, err := splitSMS(strings.Repeat("я", 67*6+1)); err == nil {
		t.Fatal("ожидался отказ")
	}
}

func TestNumbers(t *testing.T) {
	for in, want := range map[string]string{"+375 (29) 542-93-26": "+375295429326", "80291234567": "80291234567", "Priorbank": "", "12": "", "+3+75": ""} {
		if got := normNumber(in); got != want {
			t.Errorf("%q: %q != %q", in, got, want)
		}
	}
	if !sameNumber("+375291234567", "80291234567") || sameNumber("+375291234567", "+375291234568") {
		t.Fatal("sameNumber")
	}
	if to, ok := replyTarget("📩 +375290000000 · 30.11 04:12\n\nпривет"); !ok || to != "+375290000000" {
		t.Fatal(to)
	}
	if _, ok := replyTarget("📩 Priorbank · 30.11 04:12\n\nx"); ok {
		t.Fatal("банку не отвечаем")
	}
}

func TestParcel(t *testing.T) {
	if parcelErr("Result: Parcel(00000000    '....')") != nil {
		t.Fatal("ok")
	}
	if parcelErr("Result: Parcel(\n  0x00000000: ffffffff 00000010 '........'") == nil {
		t.Fatal("исключение")
	}
}
