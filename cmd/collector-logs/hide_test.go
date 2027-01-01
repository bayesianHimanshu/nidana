package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

func TestHide(t *testing.T) {
	tests := []struct{ in, want string }{
		{"payments answered 503 service_unavailable", "payments answered 503 service_unavailable"},
		{"stock answered 409 payment_declined after 3 tries", "stock answered 409 payment_declined after 3 tries"},
		{"cannot reach x: dial tcp 10.96.1.7:8093: connect: connection refused", "cannot reach x: dial tcp [address]: connect: connection refused"},
		{"dial tcp [::1]:8093: refused", "dial tcp [address]: refused"},
		{"lookup db on host:8093", "lookup db on host:[number]"},
		{"order K7QJ2MXW4T9PZL3N5R6V8Y2D1B is gone", "order [id] is gone"},
		{"order ABCDEFGHIJKLMNOPQRSTUVWXYZ is gone", "order [id] is gone"},
		{"pod catalog-7d9f8b6c54-x2x9z", "pod [id]"},
		{"item item-123456 and 123456 and 123", "item [id] and [number] and 123"},
		{"took 1.234ms, limit 2s, 1m30s", "took [duration], limit [duration], [duration]"},
		{"at 2026-12-24T16:30:00.123Z and 2026/12/24 16:30:00 and 16:30:01", "at [time] and [time] and [time]"},
		{"GET http://me:pw@host/x?access_token=abc", "GET http://[secret]@host/x?access_token=[secret]"},
		{"panic serving 10.1.1.1:5: oh\ngoroutine 7 [running]:\nmain.x()", "panic serving [address]: oh"},
		{"a\x1b[2J\r\nb\u2028c\xff", "a [2J b c?"},
		{strings.Repeat("x", maxHide+1), "[one long word]"},
		{"handleRequestWithTimeout failed", "handleRequestWithTimeout failed"},
	}
	for _, tt := range tests {
		if got := hide(tt.in, nil); got != tt.want {
			t.Errorf("hide(%q)\n= %q, want\n  %q", tt.in, got, tt.want)
		}
	}
}

func TestReplaceWord(t *testing.T) {
	for _, tt := range [][3]string{
		{"a1 a12 xa1 (a1) a1-b a1", "a1", "[id] a12 xa1 ([id]) a1-b [id]"},
		{"none", "a1", "none"},
		{"", "a1", ""},
	} {
		if got := replaceWord(tt[0], tt[1], anID); got != tt[2] {
			t.Errorf("replaceWord(%q) = %q, want %q", tt[0], got, tt[2])
		}
	}
}

func TestShorten(t *testing.T) {
	for _, s := range []string{"short", strings.Repeat("a", 300), strings.Repeat("a", 301), strings.Repeat("<", 400), strings.Repeat("é", 400), strings.Repeat(`"`, 150)} {
		got := shorten(s)
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(raw) - 2; n > incident.MaxLogText || len(got) > incident.MaxLogText || !strings.HasPrefix(s, strings.TrimSuffix(got, "…")) {
			t.Errorf("%d bytes as JSON: %s", n, raw)
		}
		if isWhole := len(s) <= 300 && s[0] != '<'; isWhole != (got == s) {
			t.Errorf("%.20q has %d bytes, and is cut: %v", s, len(s), got != s)
		}
	}
}

// BenchmarkCount shows how long a log of the biggest size takes.
func BenchmarkCount(b *testing.B) {
	line := lines("16:00:00", js("WARN", "not saved", "error", "disk answered 503 busy", "request_id", "K7QJ2MXW4T9PZL3N5R6V8Y2D1B", "order_id", "ord_K7QJ2MXW4T9PZL3N5R6V8Y2D1B"))
	log := strings.Repeat(line, maxLog/len(line)-1)
	b.SetBytes(int64(len(log)))
	for b.Loop() {
		var c counter
		if _, _, err := c.countAll(strings.NewReader(log), at("15:30:00"), until); err != nil || c.lines.Warn == 0 {
			b.Fatal(err)
		}
	}
}
