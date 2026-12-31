package prom

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Series is a list of values with the same labels.
type Series struct {
	Labels map[string]string
	Points []Point // oldest first, never empty
	// Raw is this series exactly as Prometheus sent it.
	Raw json.RawMessage
}

// Point is a value at one moment.
type Point struct {
	Time time.Time
	// Value can be NaN, such as when the query divides 0 by 0, or infinite.
	// Prometheus sends numbers as text because JSON has neither, and Go's JSON
	// encoder refuses them. So check it before you put it in an answer.
	Value float64
}

// grid is the moments a query asked about: from start to end, every step. For a
// single moment, start and end are the same and step is 0.
type grid struct {
	start, end time.Time
	step       time.Duration
	// collected means every value between start and end, at whatever moment
	// Prometheus collected it. Then there is no step.
	collected bool
}

// has reports whether t is one of the moments. Prometheus counts in milliseconds.
func (g grid) has(t time.Time) bool {
	since := t.Sub(g.start.Truncate(time.Millisecond))
	if since < 0 || t.After(g.end) {
		return false
	}
	return g.collected || since == 0 || (g.step > 0 && since%g.step == 0)
}

// parse turns the body of an answer into series. It believes nothing it can
// check.
func parse(statusCode int, status string, body []byte, asked grid) ([]Series, error) {
	var answer struct {
		Status    string   `json:"status"`
		ErrorType string   `json:"errorType"`
		Error     string   `json:"error"`
		Warnings  []string `json:"warnings"`
		Data      struct {
			ResultType string            `json:"resultType"`
			Result     []json.RawMessage `json:"result"`
		} `json:"data"`
	}
	jsonErr := json.Unmarshal(body, &answer)

	if statusCode != http.StatusOK {
		// An error page may not be JSON. The status is still worth reporting.
		if jsonErr == nil && answer.Error != "" {
			return nil, fmt.Errorf("status %s: %s: %s", status, answer.ErrorType, answer.Error)
		}
		return nil, fmt.Errorf("status %s", status)
	}
	if jsonErr != nil {
		return nil, fmt.Errorf("it is not the JSON we expect: %w", jsonErr)
	}
	if answer.Status != "success" {
		return nil, fmt.Errorf("it says %q, not success: %s: %s", answer.Status, answer.ErrorType, answer.Error)
	}
	// With a warning, some of the data may be missing. Prometheus also has
	// "infos", which are only hints about how the query is written.
	if len(answer.Warnings) > 0 {
		return nil, fmt.Errorf("it comes with a warning: %s", strings.Join(answer.Warnings, "; "))
	}
	want := "vector" // values at one moment
	if asked.step > 0 || asked.collected {
		want = "matrix" // values at many moments
	}
	if answer.Data.ResultType != want {
		return nil, fmt.Errorf("it has a result of type %q, not %q", answer.Data.ResultType, want)
	}
	// "result": [] gives an empty slice, but a missing or null result gives nil.
	if answer.Data.Result == nil {
		return nil, errors.New(`it has no "result" list`)
	}

	series := make([]Series, 0, len(answer.Data.Result))
	for i, raw := range answer.Data.Result {
		s, err := parseSeries(raw, asked)
		if err != nil {
			return nil, fmt.Errorf("series %d of %d: %w", i+1, len(answer.Data.Result), err)
		}
		series = append(series, s)
	}
	return series, nil
}

func parseSeries(raw json.RawMessage, asked grid) (Series, error) {
	var sent struct {
		Metric map[string]string `json:"metric"`
		Value  json.RawMessage   `json:"value"`  // in a vector
		Values []json.RawMessage `json:"values"` // in a matrix
	}
	if err := json.Unmarshal(raw, &sent); err != nil {
		return Series{}, fmt.Errorf("not the JSON we expect: %w", err)
	}
	points := sent.Values
	if want := asked.step == 0 && !asked.collected; want && sent.Value != nil {
		points = []json.RawMessage{sent.Value}
	}
	if sent.Metric == nil || len(points) == 0 {
		return Series{}, errors.New("it has no labels or no values")
	}

	s := Series{Labels: sent.Metric, Raw: raw}
	for _, p := range points {
		point, err := parsePoint(p)
		if err != nil {
			return Series{}, err
		}
		if !asked.has(point.Time) {
			return Series{}, fmt.Errorf("it has a value for %s, which we did not ask about", format(point.Time))
		}
		if n := len(s.Points); n > 0 && !point.Time.After(s.Points[n-1].Time) {
			return Series{}, errors.New("its values are not in order")
		}
		s.Points = append(s.Points, point)
	}
	return s, nil
}

// parsePoint reads one value, such as [1435781451.781, "0.25"].
func parsePoint(raw json.RawMessage) (Point, error) {
	var pair []json.RawMessage
	if err := json.Unmarshal(raw, &pair); err != nil || len(pair) != 2 {
		return Point{}, fmt.Errorf("value %s is not a time and a number", raw)
	}
	var seconds float64
	var text string
	if err := errors.Join(json.Unmarshal(pair[0], &seconds), json.Unmarshal(pair[1], &text)); err != nil {
		return Point{}, fmt.Errorf("value %s is not a time and a number", raw)
	}
	// ParseFloat also reads "NaN", "+Inf" and "-Inf", which is how Prometheus
	// writes them.
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return Point{}, fmt.Errorf("value %s is not a time and a number", raw)
	}
	return Point{Time: time.UnixMilli(int64(math.Round(seconds * 1000))).UTC(), Value: value}, nil
}
