package snow

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestTimes(t *testing.T) {
	// 13:00:00.75 in a zone five hours ahead of UTC is 08:00:00.75 UTC.
	in := time.Date(2026, time.December, 24, 13, 0, 0, 750_000_000, time.FixedZone("UTC+5", 5*60*60))
	text := FormatTime(in)
	if want := "2026-12-24 08:00:00"; text != want {
		t.Errorf("FormatTime = %q, want %q", text, want)
	}
	got, err := ParseTime(text)
	if want := time.Date(2026, time.December, 24, 8, 0, 0, 0, time.UTC); err != nil || !got.Equal(want) {
		t.Errorf("ParseTime(%q) = %v, %v; want %v", text, got, err, want)
	}
	for _, bad := range []string{"", "yesterday", "2026-12-24T08:00:00Z"} {
		if _, err := ParseTime(bad); err == nil {
			t.Errorf("ParseTime(%q) returned no error, want one", bad)
		}
	}
}

func TestReference(t *testing.T) {
	tests := []struct {
		name    string
		json    string
		want    Reference
		wantErr bool
	}{
		{"set", `{"link": "http://x/abc", "value": "abc"}`, "abc", false},
		{"not set", `""`, "", false},
		{"object without a value", `{"link": "http://x/abc"}`, "", true},
		{"number", `7`, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got Reference
			err := json.Unmarshal([]byte(tt.json), &got)
			if got != tt.want || (err != nil) != tt.wantErr {
				t.Errorf("Unmarshal(%s) = %q, %v; want %q, error: %v", tt.json, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestFindService(t *testing.T) {
	const checkout = `{"sys_id": "s1", "name": "checkout", "support_group": {"link": "x", "value": "t1"}}`

	tests := []struct {
		name      string
		handler   http.HandlerFunc
		wantFound bool
		wantErr   string
	}{
		{"found", reply(200, "1", `{"result": [`+checkout+`]}`), true, ""},
		{"no such service", reply(200, "0", `{"result": []}`), false, ""},
		{"filter ignored", reply(200, "2", `{"result": [`+checkout+`, {"sys_id": "s2", "name": "payments"}]}`), false, "ignored the filter"},
		{"two with the same name", reply(200, "2", `{"result": [`+checkout+`, `+checkout+`]}`), false, "2 services"},
		{"no sys_id", reply(200, "1", `{"result": [{"name": "checkout"}]}`), false, "no sys_id"},
		{"record is not an object", reply(200, "1", `{"result": ["checkout"]}`), false, "reading a service record"},
		{"null record", reply(200, "1", `{"result": [null]}`), false, "ignored the filter"},
		{"table missing", reply(404, "", `{}`), false, "404"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, time.Second, tt.handler)
			svc, found, err := c.FindService(t.Context(), "checkout")
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want one containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || found != tt.wantFound {
				t.Fatalf("FindService = found %v, error %v; want found %v and no error", found, err, tt.wantFound)
			}
			if found && (svc.SysID != "s1" || svc.SupportGroup == nil || *svc.SupportGroup != "t1" || string(svc.Raw) != checkout) {
				t.Errorf("service = %+v, want sys_id s1, team t1 and the raw record", svc)
			}
		})
	}
}
