// Package ask asks the model about a saved run and checks the answer: the prompt,
// the call, reading the answer and the check. Both "nidana explain" and the score
// use it, so the score tests exactly what a user gets.
//
// It must never know the true cause of anything.
package ask

import (
	"context"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/check"
	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/explain"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/llm"
)

const (
	// DefaultModel is the model to ask if the user names no other.
	DefaultModel = "anthropic/claude-haiku-5.5"

	// KeyVariable is the environment variable that holds the API key.
	KeyVariable = "OPENROUTER_API_KEY"

	// maxTokens is the most the model may write. Its reasoning counts too, so
	// this is far more than the answer itself needs.
	maxTokens = 16_000
)

// Question is what we ask about one run. It can be asked many times, also by
// several goroutines at once.
type Question struct {
	Prompt explain.Prompt

	run   evidence.Run
	items []incident.Evidence
}

// Call is one call to the model, in the form in which it is saved.
type Call struct {
	Asked     string         `json:"asked"` // the model that we asked for
	MaxTokens int            `json:"max_tokens"`
	Started   time.Time      `json:"started"`
	Finished  time.Time      `json:"finished"`
	Prompt    explain.Prompt `json:"prompt,omitzero"` // the score saves it once for each run instead
	Response  *llm.Response  `json:"response"`        // with the raw answer, the model, the tokens and the cost; null if none came back
	Checked   *check.Result  `json:"checked"`         // null if there is no answer
	Error     string         `json:"error"`           // why there is no answer; empty if there is one
}

// NewQuestion writes the question about a run. It returns an error if there is
// nothing to ask about, or far too much.
func NewQuestion(run evidence.Run, items []incident.Evidence) (*Question, error) {
	prompt, err := explain.NewPrompt(run, items)
	if err != nil {
		return nil, err
	}
	return &Question{Prompt: prompt, run: run, items: items}, nil
}

// Ask asks the model once and checks its answer. The Call is complete even if
// there is an error, because a failed call can cost money.
func (q *Question) Ask(ctx context.Context, client *llm.Client, model string, now func() time.Time) (Call, error) {
	call := Call{Asked: model, MaxTokens: maxTokens, Started: now().UTC(), Prompt: q.Prompt}
	resp, err := client.Ask(ctx, llm.Request{
		Model: model, System: q.Prompt.System, User: q.Prompt.User,
		SchemaName: "answer", Schema: explain.Schema, MaxTokens: maxTokens,
	})
	var answer explain.Answer
	if err == nil {
		answer, err = explain.ParseAnswer(resp.Content)
	}
	call.Finished, call.Response = now().UTC(), resp
	if err != nil {
		call.Error = err.Error()
		return call, err
	}
	result := check.Answer(answer, q.run, q.items)
	call.Checked = &result
	return call, nil
}
