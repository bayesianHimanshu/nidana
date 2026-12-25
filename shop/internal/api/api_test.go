package api

import (
	"strings"
	"testing"
)

func TestCheckID(t *testing.T) {
	for _, id := range []string{"mug", "ord_A1-b", strings.Repeat("a", 64)} {
		if err := CheckID("id", id); err != nil {
			t.Errorf("CheckID(%q) = %v, want nil", id, err)
		}
	}
	for _, id := range []string{"", "a b", "../x", "a\n", strings.Repeat("a", 65)} {
		if err := CheckID("id", id); err == nil {
			t.Errorf("CheckID(%q) = nil, want an error", id)
		}
	}
}

func TestCheckQuantity(t *testing.T) {
	for n, ok := range map[int]bool{-1: false, 0: false, 1: true, MaxQuantity: true, MaxQuantity + 1: false} {
		if err := CheckQuantity(n); (err == nil) != ok {
			t.Errorf("CheckQuantity(%d) = %v, want ok = %v", n, err, ok)
		}
	}
}

func TestCheckTokenNeverRepeatsTheValue(t *testing.T) {
	if err := CheckToken("tok_ok"); err != nil {
		t.Errorf("CheckToken(tok_ok) = %v, want nil", err)
	}
	const notAToken = "0000111122223333"
	err := CheckToken(notAToken)
	if err == nil {
		t.Fatal("a value that is not a token was accepted")
	}
	if strings.Contains(err.Error(), notAToken) {
		t.Errorf("the error repeats the value: %v", err)
	}
}
