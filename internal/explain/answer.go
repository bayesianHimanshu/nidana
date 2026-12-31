package explain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Outcome is what the answer comes down to.
type Outcome string

// The outcomes. All are equally good answers.
const (
	LikelyCause  Outcome = "likely_cause"
	NotClear     Outcome = "not_clear"
	NothingWrong Outcome = "nothing_wrong"
)

// Confidence is how well the model thinks that the evidence supports the outcome.
// It is in words, because a percentage would look more exact than it is.
type Confidence string

// The levels of confidence.
const (
	Low    Confidence = "low"
	Medium Confidence = "medium"
	High   Confidence = "high"
)

// Claim is one statement, with the evidence that it rests on.
type Claim struct {
	Text     string   `json:"text"`
	Evidence []string `json:"evidence"` // IDs, such as "E4"
}

// Answer is the model's answer.
type Answer struct {
	Outcome         Outcome    `json:"outcome"`
	Summary         string     `json:"summary"`
	Claims          []Claim    `json:"claims"`
	SuspectedChange *string    `json:"suspected_change"` // the ID of a change, or null
	Confidence      Confidence `json:"confidence"`
	CouldNotCheck   []string   `json:"could_not_check"`
	NextCheck       string     `json:"next_check"`
}

// Schema is the JSON schema of an Answer. In strict mode every field must be
// required, and no other may be allowed.
var Schema = json.RawMessage(`{
	"type": "object",
	"additionalProperties": false,
	"required": ["outcome", "summary", "claims", "suspected_change", "confidence", "could_not_check", "next_check"],
	"properties": {
		"outcome": {"type": "string", "enum": ["likely_cause", "not_clear", "nothing_wrong"]},
		"summary": {"type": "string"},
		"claims": {
			"type": "array",
			"items": {
				"type": "object",
				"additionalProperties": false,
				"required": ["text", "evidence"],
				"properties": {
					"text": {"type": "string"},
					"evidence": {"type": "array", "items": {"type": "string"}}
				}
			}
		},
		"suspected_change": {"anyOf": [{"type": "string"}, {"type": "null"}]},
		"confidence": {"type": "string", "enum": ["low", "medium", "high"]},
		"could_not_check": {"type": "array", "items": {"type": "string"}},
		"next_check": {"type": "string"}
	}
}`)

// ParseAnswer reads the model's answer. Not every provider enforces the schema,
// so it checks the form again.
func ParseAnswer(content string) (Answer, error) {
	a, err := parse(content)
	if err != nil {
		return Answer{}, fmt.Errorf("the answer does not have the form we asked for: %w", err)
	}
	return a, nil
}

func parse(content string) (Answer, error) {
	var a Answer
	dec := json.NewDecoder(bytes.NewReader([]byte(content)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return a, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return a, errors.New("there is more text after it")
	}

	switch a.Outcome {
	case LikelyCause, NotClear, NothingWrong:
	default:
		return a, fmt.Errorf("unknown outcome %q", a.Outcome)
	}
	switch a.Confidence {
	case Low, Medium, High:
	default:
		return a, fmt.Errorf("unknown confidence %q", a.Confidence)
	}
	if strings.TrimSpace(a.Summary) == "" {
		return a, errors.New("it has no summary")
	}
	return a, nil
}
