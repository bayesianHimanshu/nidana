package main

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
)

// This file takes IDs, and what else is different each time, out of a text. Then the
// same problem is one group, and no ID of an order or a request leaves the collector.
//
// It knows an ID in two ways: because another field of the same line says that it is
// one, or because it looks like one. A name of a person looks like any other word, so
// this cannot find one.

// maxHide is how much of a text we look at, in bytes. We show far less.
const maxHide = 4 << 10

// What is put in place of something. Not <id>, because < takes 6 bytes in JSON.
const (
	anID      = "[id]"
	aSecret   = "[secret]"
	aNumber   = "[number]"
	aTime     = "[time]"
	aDuration = "[duration]"
	anAddress = "[address]"
	anEmail   = "[email]"
)

// patterns are used in this order.
var patterns = []struct {
	find *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`://[^/@\s]+@`), "://" + aSecret + "@"}, // a user and a password in a URL
	{regexp.MustCompile(`(?i)([\w-]*(?:password|passwd|secret|token|api[_-]?key|authorization)[\w-]*"?\s*[=:]\s*"?)(?:bearer\s+)?[^\s",;]+`), "${1}" + aSecret},
	{regexp.MustCompile(`(?i)\bbearer\s+[^\s",;]+`), "bearer " + aSecret},
	{regexp.MustCompile(`[\w.+%-]+@[\w-]+(\.[\w-]+)+`), anEmail},
	{regexp.MustCompile(`\b\d{4}[-/]\d\d[-/]\d\d([T ]\d\d:\d\d(:\d\d)?([.,]\d+)?(Z|[+-]\d\d:?\d\d)?)?\b`), aTime},
	{regexp.MustCompile(`\b\d\d:\d\d:\d\d([.,]\d+)?\b`), aTime},
	{regexp.MustCompile(`(?i)\b[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}\b`), anID},
	{regexp.MustCompile(`\b\d{1,3}(\.\d{1,3}){3}(:\d+)?\b`), anAddress},
	{regexp.MustCompile(`(?i)\[[0-9a-f:.]*:[0-9a-f:.]*\](:\d+)?`), anAddress}, // IPv6, with a port
	{regexp.MustCompile(`\b(\d+(\.\d+)?(ns|us|µs|ms|s|m|h))+\b`), aDuration},
}

// words finds everything that can be a whole ID.
var words = regexp.MustCompile(`[A-Za-z0-9_-]+`)

// hide replaces what is different each time, and makes one line of the text. ids are
// the IDs that other fields have.
func hide(s string, ids []string) string {
	// A panic that a web server caught comes with its whole stack.
	s, _, _ = strings.Cut(s, "\ngoroutine ")
	s = oneLine(s)
	if len(s) > maxHide {
		// Not in the middle of a word: half an ID may not look like one.
		end := strings.LastIndexByte(s[:maxHide], ' ')
		if end < 0 {
			return "[one long word]"
		}
		s = s[:end]
	}
	for _, id := range ids {
		s = replaceWord(s, id, anID)
	}
	for _, p := range patterns {
		s = p.find.ReplaceAllString(s, p.with)
	}
	return words.ReplaceAllStringFunc(s, func(word string) string {
		switch {
		case looksLikeID(word):
			return anID
		case len(word) >= 4 && strings.Trim(word, "0123456789") == "":
			return aNumber // not shorter ones, such as the status 503
		}
		return word
	})
}

// oneLine replaces everything that cannot be printed, and every run of white space,
// with one space.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, strings.ToValidUTF8(s, "?"))
	return strings.Join(strings.Fields(s), " ")
}

// isKnownPrefix has the beginnings that IDs and tokens often have, before a "_".
var isKnownPrefix = map[string]bool{
	"tok": true, "token": true, "key": true, "sk": true, "pk": true, "req": true, "ord": true, "ch": true, "cus": true, "usr": true,
}

// looksLikeID reports whether a part of the word is unlike any real word: letters and
// digits mixed, a long number, or very long capitals.
func looksLikeID(word string) bool {
	if prefix, _, found := strings.Cut(word, "_"); found && isKnownPrefix[prefix] {
		return true
	}
	parts := strings.FieldsFunc(word, func(r rune) bool { return r == '-' || r == '_' })
	for _, part := range parts {
		hasDigit := strings.ContainsAny(part, "0123456789")
		hasLetter := strings.Trim(part, "0123456789") != ""
		switch {
		case hasDigit && hasLetter && len(part) >= 8,
			hasDigit && !hasLetter && len(part) >= 4 && len(parts) > 1,
			len(part) >= 16 && strings.ToUpper(part) == part && hasLetter,
			len(part) >= 32:
			return true
		}
	}
	return false
}

// idsIn returns the values of all fields whose name says that they hold an ID or
// something private, also of fields inside other fields.
func idsIn(fields map[string]any) []string {
	var ids []string
	for name, value := range fields {
		switch v := value.(type) {
		case map[string]any:
			ids = append(ids, idsIn(v)...)
		case string:
			if id := oneLine(v); id != "" && isPrivate(name) {
				ids = append(ids, id)
			}
		case json.Number:
			if isPrivate(name) {
				ids = append(ids, v.String())
			}
		}
	}
	return ids
}

// private are words in the names of fields that hold something private.
var private = []string{"token", "password", "secret", "email", "phone", "card", "customer", "user"}

func isPrivate(name string) bool {
	if name == "id" || strings.HasSuffix(name, "_id") || strings.HasSuffix(name, "Id") || strings.HasSuffix(name, "ID") {
		return true
	}
	name = strings.ToLower(name)
	for _, word := range private {
		if strings.Contains(name, word) {
			return true
		}
	}
	return false
}

// replaceWord replaces old wherever it is not just a part of a longer word. So the ID
// "a1" does not change "a12".
func replaceWord(s, old, with string) string {
	isWord := func(b byte) bool {
		return b == '-' || b == '_' || (b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
	}
	var out strings.Builder
	start := 0 // everything before it is in out
	for from := 0; ; {
		i := strings.Index(s[from:], old)
		if i < 0 {
			out.WriteString(s[start:])
			return out.String()
		}
		i += from
		end := i + len(old)
		if (i > 0 && isWord(s[i-1])) || (end < len(s) && isWord(s[end])) {
			from = i + 1
			continue
		}
		out.WriteString(s[start:i] + with)
		start, from = end, end
	}
}
