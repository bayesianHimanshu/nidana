package main

import (
	"fmt"
	"slices"
	"strings"
)

// The operators fakesnow understands. Real ServiceNow has many more.
const (
	opEquals       = "="
	opAtLeast      = ">="
	opAtMost       = "<="
	supportedQuery = "fakesnow supports only field=value, field>=value and field<=value, joined with ^"
)

// condition is one part of an encoded query, such as
// "work_start>=2026-12-17 00:00:00".
type condition struct {
	field string
	op    string
	value string
}

// matches reports whether a record's value for c.field satisfies c.
//
// Values are compared as strings. That is correct for our date format
// ("2006-01-02 15:04:05" sorts in time order) and for exact matches,
// which is all fakesnow needs.
func (c condition) matches(value string) bool {
	switch c.op {
	case opEquals:
		return value == c.value
	case opAtLeast:
		return value >= c.value
	case opAtMost:
		return value <= c.value
	}
	return false
}

// parseQuery parses a small part of ServiceNow's encoded query syntax
// (the sysparm_query parameter). fields lists the table's field names.
//
// Anything it does not understand is an error. Real ServiceNow ignores
// invalid parts of a query, which can quietly return the wrong records;
// fakesnow refuses instead.
func parseQuery(query string, fields []string) ([]condition, error) {
	if query == "" {
		return nil, nil
	}

	var conds []condition
	for _, part := range strings.Split(query, "^") {
		c, err := parseCondition(part, fields)
		if err != nil {
			return nil, err
		}
		conds = append(conds, c)
	}
	return conds, nil
}

// parseCondition parses one part of a query, such as "number=CHG0030001".
func parseCondition(part string, fields []string) (condition, error) {
	if part == "" {
		return condition{}, fmt.Errorf("empty query part; %s", supportedQuery)
	}

	// The field name runs up to the first character that cannot be in one.
	// ServiceNow field names are lower case, so keywords such as ORDERBY,
	// OR and NQ end up with an empty field name and are rejected below.
	end := strings.IndexFunc(part, func(r rune) bool { return !isFieldChar(r) })
	if end <= 0 {
		return condition{}, fmt.Errorf("unsupported query part %q; %s", part, supportedQuery)
	}
	field, rest := part[:end], part[end:]

	// Check the two-character operators before "=".
	var op string
	switch {
	case strings.HasPrefix(rest, opAtLeast):
		op = opAtLeast
	case strings.HasPrefix(rest, opAtMost):
		op = opAtMost
	case strings.HasPrefix(rest, opEquals):
		op = opEquals
	default:
		return condition{}, fmt.Errorf("unsupported query part %q; %s", part, supportedQuery)
	}

	if !slices.Contains(fields, field) {
		return condition{}, fmt.Errorf("unknown field %q in query", field)
	}
	return condition{field: field, op: op, value: rest[len(op):]}, nil
}

// isFieldChar reports whether r can appear in a field name. The dot lets
// "cmdb_ci.name" through as one name, so it is reported as an unknown field.
func isFieldChar(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '.'
}
