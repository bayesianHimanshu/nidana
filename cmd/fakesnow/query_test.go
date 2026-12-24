package main

import (
	"slices"
	"strings"
	"testing"
)

var testFields = []string{"sys_id", "number", "cmdb_ci", "work_start"}

func TestParseQuery(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  []condition
	}{
		{"empty", "", nil},
		{"equals", "number=CHG0030001", []condition{{"number", "=", "CHG0030001"}}},
		{"empty value", "cmdb_ci=", []condition{{"cmdb_ci", "=", ""}}},
		{"value with equals sign", "number=a=b", []condition{{"number", "=", "a=b"}}},
		{
			"two conditions with dates",
			"cmdb_ci=abc^work_start>=2026-12-17 00:00:00",
			[]condition{{"cmdb_ci", "=", "abc"}, {"work_start", ">=", "2026-12-17 00:00:00"}},
		},
		{"at most", "work_start<=2026-12-17", []condition{{"work_start", "<=", "2026-12-17"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseQuery(tt.query, testFields)
			if err != nil {
				t.Fatalf("parseQuery(%q) returned error: %v", tt.query, err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("parseQuery(%q) = %v, want %v", tt.query, got, tt.want)
			}
		})
	}
}

func TestParseQueryErrors(t *testing.T) {
	tests := []struct {
		name    string
		query   string
		wantErr string // a piece of the expected error message
	}{
		{"not equals", "number!=CHG1", "unsupported query part"},
		{"greater than", "work_start>2026-12-17", "unsupported query part"},
		{"like", "numberLIKECHG", "unsupported query part"},
		{"or", "number=a^ORnumber=b", "unsupported query part"},
		{"order by", "number=a^ORDERBYnumber", "unsupported query part"},
		{"new query", "number=a^NQnumber=b", "unsupported query part"},
		{"no operator", "number", "unsupported query part"},
		{"empty part", "number=a^^cmdb_ci=b", "empty query part"},
		{"trailing caret", "number=a^", "empty query part"},
		{"unknown field", "state=3", `unknown field "state"`},
		{"dot-walking", "cmdb_ci.name=checkout", `unknown field "cmdb_ci.name"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseQuery(tt.query, testFields)
			if err == nil {
				t.Fatalf("parseQuery(%q) returned no error, want one containing %q", tt.query, tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("parseQuery(%q) error = %q, want it to contain %q", tt.query, err, tt.wantErr)
			}
		})
	}
}

func TestConditionMatches(t *testing.T) {
	tests := []struct {
		cond  condition
		value string
		want  bool
	}{
		{condition{"number", "=", "CHG1"}, "CHG1", true},
		{condition{"number", "=", "CHG1"}, "CHG2", false},
		{condition{"work_start", ">=", "2026-12-17 00:00:00"}, "2026-12-17 00:00:00", true},
		{condition{"work_start", ">=", "2026-12-17 00:00:00"}, "2026-12-16 23:59:59", false},
		{condition{"work_start", "<=", "2026-12-17 00:00:00"}, "2026-12-16 23:59:59", true},
		{condition{"work_start", "<=", "2026-12-17 00:00:00"}, "2026-12-17 00:00:01", false},
		// A date without a time sorts before every time on that day.
		{condition{"work_start", ">=", "2026-12-17"}, "2026-12-17 00:00:00", true},
	}
	for _, tt := range tests {
		if got := tt.cond.matches(tt.value); got != tt.want {
			t.Errorf("%v.matches(%q) = %v, want %v", tt.cond, tt.value, got, tt.want)
		}
	}
}
