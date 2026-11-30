package main

import (
	"errors"
	"strings"
	"unicode/utf16"
)

// GSM 03.38: базовая таблица (1 септет) и расширенная (2 септета: ESC + символ).
const (
	gsmBasic = "@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?" +
		"¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà"
	gsmExt = "^{}\\[~]|€\f"
)

// Сколько всего частей разрешаем (больше — это уже не SMS, а письмо).
const maxParts = 6

// splitSMS делит текст на части так же, как это сделал бы телефон:
// только символы GSM — 160 септетов (в составном SMS 153 на часть),
// иначе UCS-2 — 70 единиц UTF-16 (67 на часть). Суррогатные пары не рвём.
func splitSMS(text string) ([]string, error) {
	if text == "" {
		return nil, errors.New("пустой текст")
	}
	gsm := true
	for _, r := range text {
		if !strings.ContainsRune(gsmBasic, r) && !strings.ContainsRune(gsmExt, r) {
			gsm = false
			break
		}
	}
	single, multi := 70, 67
	cost := func(r rune) int { return len(utf16.Encode([]rune{r})) }
	if gsm {
		single, multi = 160, 153
		cost = func(r rune) int {
			if strings.ContainsRune(gsmExt, r) {
				return 2
			}
			return 1
		}
	}
	total := 0
	for _, r := range text {
		total += cost(r)
	}
	if total <= single {
		return []string{text}, nil
	}
	var parts []string
	var cur []rune
	n := 0
	for _, r := range text {
		c := cost(r)
		if n+c > multi {
			parts = append(parts, string(cur))
			cur, n = nil, 0
		}
		cur = append(cur, r)
		n += c
	}
	parts = append(parts, string(cur))
	if len(parts) > maxParts {
		return nil, errors.New("слишком длинный текст: больше 6 SMS")
	}
	return parts, nil
}

// normNumber: «+375 (29) 123-45-67» -> «+375291234567»; 8029… оставляем как есть
// (местный формат, сеть МТС его понимает). Пустая строка — не номер.
func normNumber(s string) string {
	var b strings.Builder
	for i, r := range strings.TrimSpace(s) {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' && i == 0:
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '(' || r == ')':
		default:
			return ""
		}
	}
	n := b.String()
	if d := strings.TrimPrefix(n, "+"); len(d) < 3 || len(d) > 15 {
		return ""
	}
	return n
}

func allowed(num string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(num, p) {
			return true
		}
	}
	return false
}

func esc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}
