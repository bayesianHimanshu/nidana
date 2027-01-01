package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// maxGroups is how many different messages of one log we count. Every one of them
// needs memory.
const maxGroups = 200

// counter counts the lines of one log. Lines that say the same are one group.
type counter struct {
	lines   incident.LogLines // all of them
	full    incident.LogLines // those without a group, because there were too many
	groups  map[message]*group
	isPanic bool // the last line was part of a Go panic
}

// message is what a group has in common.
type message struct{ level, text, err string }

type group struct {
	message
	count       int
	first, last time.Time
}

// add counts one line.
func (c *counter) add(at time.Time, line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	if line[0] == '{' {
		c.isPanic = false
		m, ok := parse(line)
		if !ok {
			// Whatever it is, it can have any of the fields that we never show.
			c.lines.Unreadable++
			return
		}
		c.lines.Add(m.level, 1)
		c.count(m, at)
		return
	}

	// Something that did not go through the program's logger, such as a panic. Of
	// that, the first line says what happened, and the rest is where.
	c.lines.Text++
	if c.isPanic {
		return
	}
	c.isPanic = bytes.HasPrefix(line, []byte("panic: ")) || bytes.HasPrefix(line, []byte("fatal error: "))
	c.count(message{level: incident.LevelText, text: shorten(hide(string(line), nil))}, at)
}

func (c *counter) count(m message, at time.Time) {
	g := c.groups[m] // reading from a nil map is fine
	if g == nil {
		if len(c.groups) == maxGroups {
			c.full.Add(m.level, 1)
			return
		}
		if c.groups == nil {
			c.groups = map[message]*group{}
		}
		g = &group{message: m, first: at, last: at}
		c.groups[m] = g
	}
	g.count++
	// Two lines written at the same moment can be the wrong way round.
	if at.Before(g.first) {
		g.first = at
	}
	if at.After(g.last) {
		g.last = at
	}
}

// pick returns at most most groups, and the lines of all others. Errors, warnings and
// text come before the rest, and then what was there most often. But the groups it
// returns are in alphabetical order, which says nothing about what matters.
func (c *counter) pick(most int) (picked []*group, leftOut incident.LogLines) {
	rank := func(g *group) int {
		switch g.level {
		case incident.LevelError, incident.LevelWarn, incident.LevelText:
			return 0
		}
		return 1
	}
	byText := func(a, b *group) int {
		return cmp.Or(cmp.Compare(a.text, b.text), cmp.Compare(a.err, b.err), cmp.Compare(a.level, b.level))
	}
	for _, g := range c.groups {
		picked = append(picked, g)
	}
	slices.SortFunc(picked, func(a, b *group) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(b.count, a.count), byText(a, b))
	})
	leftOut = c.full
	if len(picked) > most {
		for _, g := range picked[most:] {
			leftOut.Add(g.level, g.count)
		}
		picked = picked[:most]
	}
	slices.SortFunc(picked, byText)
	return picked, leftOut
}

// parse reads a line of JSON. It returns only the level, the message and the error.
// The other fields are used to find IDs in those, and then forgotten.
func parse(line []byte) (message, bool) {
	var fields map[string]any
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.UseNumber() // keep a number as it was written
	if err := dec.Decode(&fields); err != nil || dec.InputOffset() != int64(len(line)) {
		return message{}, false
	}
	text := func(names ...string) string {
		for _, name := range names {
			if s, ok := fields[name].(string); ok {
				return s
			}
		}
		return ""
	}
	ids := idsIn(fields)
	// The longest first, because one can be a part of another.
	slices.SortFunc(ids, func(a, b string) int { return cmp.Or(cmp.Compare(len(b), len(a)), cmp.Compare(a, b)) })
	return message{
		level: level(text("level", "severity")),
		text:  shorten(hide(text("msg", "message"), ids)),
		err:   shorten(hide(text("error", "err"), ids)),
	}, true
}

// level turns a level, as programs write it, into one of ours.
func level(s string) string {
	s = strings.ToUpper(s)
	for _, l := range []struct{ start, level string }{
		{"ERR", incident.LevelError}, {"FATAL", incident.LevelError}, {"PANIC", incident.LevelError}, {"CRIT", incident.LevelError},
		{"WARN", incident.LevelWarn}, {"INFO", incident.LevelInfo}, {"DEBUG", incident.LevelDebug},
	} {
		if strings.HasPrefix(s, l.start) { // also "ERROR+2", which Go can write
			return l.level
		}
	}
	return incident.LevelOther
}

// shorten cuts a text so that it has at most MaxLogText bytes as JSON.
func shorten(s string) string {
	const more = "…"
	size, fits := 0, 0 // fits is how much of s has room together with more
	for i, r := range s {
		switch r {
		case '<', '>', '&':
			size += 6 // such as \u003c
		case '"', '\\':
			size += 2
		default:
			size += len(string(r))
		}
		if size > incident.MaxLogText {
			return s[:fits] + more
		}
		if size <= incident.MaxLogText-len(more) {
			fits = i + len(string(r))
		}
	}
	return s
}
