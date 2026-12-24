package snow

import (
	"fmt"
	"strings"
)

// Query asks for the records in Table that satisfy every condition in Where.
type Query struct {
	Table string
	Where []Condition
}

// Condition is one filter, such as {"work_start", "<=", "2026-12-17 00:00:00"}.
type Condition struct {
	Field string
	Op    string // "=", ">=" or "<="
	Value string
}

// String returns q in a readable form, for logs and for Evidence.Query.
func (q Query) String() string {
	return q.Table + "?sysparm_query=" + q.join()
}

// encode returns the value for sysparm_query. It refuses a value containing
// "^", which separates conditions: such a value could add filters of its own.
func (q Query) encode() (string, error) {
	for _, c := range q.Where {
		if strings.Contains(c.Value, "^") {
			return "", fmt.Errorf("value %q for %s must not contain ^", c.Value, c.Field)
		}
	}
	return q.join(), nil
}

// join writes the conditions in ServiceNow's encoded query syntax.
func (q Query) join() string {
	parts := make([]string, 0, len(q.Where))
	for _, c := range q.Where {
		parts = append(parts, c.Field+c.Op+c.Value)
	}
	return strings.Join(parts, "^")
}
