package snow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// timeFormat is ServiceNow's date-time format. Stored values are in UTC.
const timeFormat = "2006-01-02 15:04:05"

// FormatTime writes t the way ServiceNow does. Fractions of a second are
// dropped, because ServiceNow only keeps whole seconds.
func FormatTime(t time.Time) string {
	return t.UTC().Format(timeFormat)
}

// ParseTime reads a time written by ServiceNow. An empty value is an error,
// so a caller for whom empty means something must check for it first.
func ParseTime(value string) (time.Time, error) {
	t, err := time.Parse(timeFormat, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("%q is not a ServiceNow date: %w", value, err)
	}
	return t, nil
}

// Reference is a field that points to another record. It holds that record's
// sys_id, or "" if the field is not set.
type Reference string

// UnmarshalJSON reads a reference. ServiceNow sends {"link": ..., "value": ...}
// for one that is set, and a plain empty string for one that is not.
func (r *Reference) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err == nil {
		*r = Reference(text)
		return nil
	}
	var object struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(data, &object); err != nil {
		return err
	}
	if object.Value == "" {
		return errors.New("reference has no value")
	}
	*r = Reference(object.Value)
	return nil
}

// Service is a record from the cmdb_ci_service table.
type Service struct {
	SysID string `json:"sys_id"`
	Name  string `json:"name"`
	// SupportGroup is the team. It is "" if ServiceNow says no team is set,
	// and nil if the record came without the field, so we cannot tell.
	SupportGroup *Reference `json:"support_group"`

	Query Query           `json:"-"` // the query that found it
	Raw   json.RawMessage `json:"-"` // the record as ServiceNow sent it
}

// FindService looks up a service by its name. found is false if ServiceNow
// looked and has no such service. Every other problem is an error.
func (c *Client) FindService(ctx context.Context, name string) (svc Service, found bool, err error) {
	q := Query{Table: "cmdb_ci_service", Where: []Condition{{"name", "=", name}}}
	records, err := c.List(ctx, q)
	if err != nil {
		return Service{}, false, err
	}
	if len(records) == 0 {
		return Service{}, false, nil
	}

	for _, raw := range records {
		svc = Service{Query: q, Raw: raw}
		if err := json.Unmarshal(raw, &svc); err != nil {
			return Service{}, false, fmt.Errorf("reading a service record: %w", err)
		}
		if svc.Name != name {
			return Service{}, false, fmt.Errorf("asked ServiceNow for service %q but got %q; it may have ignored the filter", name, svc.Name)
		}
		if svc.SysID == "" {
			return Service{}, false, fmt.Errorf("service %q has no sys_id", name)
		}
	}
	if len(records) > 1 {
		return Service{}, false, fmt.Errorf("ServiceNow has %d services named %q; cannot tell which one is meant", len(records), name)
	}
	return svc, true, nil
}
