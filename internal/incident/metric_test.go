package incident

import (
	"encoding/json"
	"testing"
	"time"
)

func ptr[T any](v T) *T { return &v }

func duration() Fact {
	usual := Range{From: 0.01, To: ptr(0.025)}
	return Fact{Kind: FactMetric, Subject: MetricDuration, Metric: &Metric{
		Of: Of{Method: "POST", Route: "/orders"}, Unit: "seconds",
		Now: &Range{From: 10}, Usual: &Usual{usual, usual, usual}, Earlier: 6, Requests: ptr(int64(20)),
	}}
}

func number(name string, of Of, v float64) Fact {
	return Fact{Kind: FactMetric, Subject: name, Metric: &Metric{Of: of, Unit: UnitOf(name), Now: ptr(Exactly(v))}}
}

func state(value string, answered *time.Time) Fact {
	return Fact{Kind: FactState, Subject: "checkout-1", Value: value, State: &State{LastSeen: time.Now(), LastAnswered: answered}}
}

func TestCheckAccepts(t *testing.T) {
	connections := number(MetricConnections, Of{}, 5)
	connections.Metric.Limit = ptr(5.0)
	silent := duration()
	silent.Metric.Now, silent.Metric.Missing, silent.Metric.Requests = nil, MissingSilent, nil
	few := duration()
	few.Metric.Now, few.Metric.Missing, few.Metric.Requests = nil, TooFewRequests, ptr(int64(19))
	for name, f := range map[string]Fact{
		"change":         {Kind: FactChange},
		"owner":          {Kind: FactOwner},
		"percentile":     duration(),
		"silent":         silent,
		"too few":        few,
		"share":          number(MetricErrorShare, Of{Method: "GET", Route: "/products"}, 1),
		"failed calls":   number(MetricFailedCalls, Of{Target: "payments", Outcome: "timed out"}, 0),
		"calls received": number(MetricCallsReceived, Of{Caller: "storefront", Outcome: "success"}, 0.4),
		"transactions":   number(MetricFailedTransactions, Of{Outcome: "other"}, 0),
		"connections":    connections,
		"answering":      state(StateAnswering, ptr(time.Now())),
		"never answered": state(StateNotAnswering, nil),
	} {
		if err := f.Check(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCheckRefuses(t *testing.T) {
	edit := func(change func(*Metric)) Fact {
		f := duration()
		change(f.Metric)
		return f
	}
	for name, f := range map[string]Fact{
		"owner with a metric":       {Kind: FactOwner, Metric: &Metric{}},
		"change with a state":       {Kind: FactChange, State: &State{}},
		"metric without one":        {Kind: FactMetric, Subject: MetricRequests},
		"unknown state":             state("tired", nil),
		"answering but never did":   state(StateAnswering, nil),
		"state without a time":      {Kind: FactState, Subject: "a", Value: StateGone, State: &State{}},
		"unknown number":            number("luck", Of{}, 1),
		"wrong unit":                edit(func(m *Metric) { m.Unit = "hours" }),
		"number and a reason":       edit(func(m *Metric) { m.Missing = NoData }),
		"no number and no reason":   edit(func(m *Metric) { m.Now, m.Requests = nil, nil }),
		"unknown reason":            edit(func(m *Metric) { m.Now, m.Requests, m.Missing = nil, nil, "lost" }),
		"usual from too few":        edit(func(m *Metric) { m.Earlier = 5 }),
		"enough, but no usual":      edit(func(m *Metric) { m.Usual = nil }),
		"range the wrong way round": edit(func(m *Metric) { m.Now = &Range{From: 2, To: ptr(1.0)} }),
		"usual not in order":        edit(func(m *Metric) { m.Usual.Lowest = Range{From: 1, To: ptr(2.0)} }),
		"percentile without count":  edit(func(m *Metric) { m.Requests = nil }),
		"percentile of too few":     edit(func(m *Metric) { m.Requests = ptr(int64(19)) }),
		"no route":                  edit(func(m *Metric) { m.Of.Route = "" }),
		"a target it cannot have":   edit(func(m *Metric) { m.Of.Target = "payments" }),
		"share above 1":             number(MetricErrorShare, Of{Method: "GET", Route: "/"}, 1.01),
		"below zero":                number(MetricFailedTransactions, Of{Outcome: "other"}, -1),
		"connections without limit": number(MetricConnections, Of{}, 1),
	} {
		if err := f.Check(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// Facts of the kinds we had before must look exactly the same as they did.
func TestOldKindsAreUnchanged(t *testing.T) {
	got, err := json.Marshal(Fact{Kind: FactOwner, ServiceID: "checkout", Subject: "Checkout", Value: "a@shop.example",
		Time: time.Date(2026, time.December, 24, 12, 0, 0, 0, time.UTC)})
	const want = `{"kind":"owner","service_id":"checkout","subject":"Checkout","value":"a@shop.example","time":"2026-12-24T12:00:00Z","end":null}`
	if err != nil || string(got) != want {
		t.Errorf("got %s, %v; want %s", got, err, want)
	}
}

func TestMetricAsJSON(t *testing.T) {
	const want = `{"of":{"method":"POST","route":"/orders"},"unit":"seconds","now":{"from":10,"to":null},"missing":"",` +
		`"usual":{"median":{"from":0.01,"to":0.025},"lowest":{"from":0.01,"to":0.025},"highest":{"from":0.01,"to":0.025}},"earlier":6,"requests":20}`
	got, err := json.Marshal(duration().Metric)
	if err != nil || string(got) != want {
		t.Errorf("got %s, %v; want %s", got, err, want)
	}
}
