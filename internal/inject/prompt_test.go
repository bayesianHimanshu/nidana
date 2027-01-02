package inject

import (
	"strings"
	"testing"

	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/explain"
	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// giveaways has words for each fault that would hint at it. They must not be in
// what we tell the model, or a right answer would prove nothing.
var giveaways = map[string][]string{
	"checkout-discount": {"discount", "quantity", "two or more", "5%", "percent off", "price", "pricing", "total", "amount", "cents", "order", "charge", "bad release"},
	"checkout-order-id": {"order", "base64", "encoding", "random", "shorter", "length", "character", "slash", "plus sign", "400", "bad request", "502",
		"inventory", "stock", "reserv", "the wait", "settings", "sale", "bad release", "harmless", "decoy"},
	"payments-limit": {"payment", "limit", "charge", "amount", "cents", "dollar", "$", "5,000", "5000", "refuse", "400", "bad request", "502",
		"the wait", "shorten", "timeout", "other service", "another service", "calls it", "depend", "order", "lamp", "bad release", "harmless", "decoy"},
}

// TestPromptDoesNotHint is here and not beside the prompt, because nothing else
// may know the faults.
func TestPromptDoesNotHint(t *testing.T) {
	// The rules are the same for every run, so any run will do.
	p, err := explain.NewPrompt(evidence.Run{Service: "x"}, []incident.Evidence{{ID: "E1", Fact: incident.Fact{Kind: incident.FactOwner}}})
	if err != nil {
		t.Fatal(err)
	}
	told := strings.ToLower(p.System + string(explain.Schema))
	for _, f := range Faults() {
		words := giveaways[f.Name]
		if len(words) == 0 {
			t.Errorf("%s: add the words that would give it away", f.Name)
		}
		words = append(words, f.Name, f.Service, f.Summary, f.Description)
		words = append(words, f.AlsoBreaks...)
		for _, h := range f.Harmless {
			words = append(words, h.Summary)
		}
		for _, word := range words {
			if strings.Contains(told, strings.ToLower(word)) {
				t.Errorf("%s: the prompt contains %q", f.Name, word)
			}
		}
	}
}
