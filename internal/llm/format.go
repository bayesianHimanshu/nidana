package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// payload is what OpenRouter expects.
type payload struct {
	Model          string         `json:"model"`
	Messages       []message      `json:"messages"`
	MaxTokens      int            `json:"max_tokens"`
	ResponseFormat responseFormat `json:"response_format"`
	Provider       provider       `json:"provider"`
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type responseFormat struct {
	Type       string     `json:"type"`
	JSONSchema jsonSchema `json:"json_schema"`
}

type jsonSchema struct {
	Name   string          `json:"name"`
	Strict bool            `json:"strict"`
	Schema json.RawMessage `json:"schema"`
}

// provider says which of the companies that run the model may answer.
type provider struct {
	// RequireParameters leaves out those that would ignore a part of our request,
	// such as the schema.
	RequireParameters bool `json:"require_parameters"`
	// DataCollection "deny" leaves out those that may keep our text.
	DataCollection string `json:"data_collection"`
}

func newPayload(q Request) payload {
	return payload{
		Model:     q.Model,
		Messages:  []message{{"system", q.System}, {"user", q.User}},
		MaxTokens: q.MaxTokens,
		ResponseFormat: responseFormat{
			Type:       "json_schema",
			JSONSchema: jsonSchema{Name: q.SchemaName, Strict: true, Schema: q.Schema},
		},
		Provider: provider{RequireParameters: true, DataCollection: "deny"},
	}
}

// reply is what OpenRouter sends, as far as we use it.
type reply struct {
	Model   string          `json:"model"`
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		FinishReason string          `json:"finish_reason"`
		Error        json.RawMessage `json:"error"`
		Message      struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int      `json:"prompt_tokens"`
		CompletionTokens int      `json:"completion_tokens"`
		Cost             *float64 `json:"cost"`
	} `json:"usage"`
}

// read fills resp from its Body, and returns an error unless there is a complete
// answer. A status of 200 alone does not mean that there is one: OpenRouter also
// sends it if the model fails after it has started.
func (c *Client) read(resp *Response) error {
	var r reply
	jsonErr := json.Unmarshal([]byte(resp.Body), &r)

	// Decoding turns \u escapes into characters, so look for the key again.
	resp.Model = c.withoutKey(r.Model)
	resp.InputTokens = r.Usage.PromptTokens
	resp.OutputTokens = r.Usage.CompletionTokens
	resp.Cost = r.Usage.Cost
	if len(r.Choices) > 0 {
		resp.FinishReason = c.withoutKey(r.Choices[0].FinishReason)
		resp.Content = c.withoutKey(r.Choices[0].Message.Content)
	}

	// %q below writes control characters as \x1b and so on, so that text from the
	// other side cannot change what the terminal shows.
	if resp.Status != http.StatusOK {
		why := c.explain(r.Error)
		if why == "" {
			why = "no reason given"
		}
		return fmt.Errorf("OpenRouter answered %d %s: %s", resp.Status, http.StatusText(resp.Status), why)
	}
	if jsonErr != nil {
		return fmt.Errorf("the response is not the JSON we expect: %w", c.hideKey(jsonErr))
	}
	if why := c.explain(r.Error); why != "" {
		return fmt.Errorf("OpenRouter answered 200, but with an error: %s", why)
	}
	if len(r.Choices) == 0 {
		return errors.New("the response has no answer in it")
	}
	if why := c.explain(r.Choices[0].Error); why != "" {
		return fmt.Errorf("the model failed while it was answering: %s", why)
	}
	switch resp.FinishReason {
	case "stop":
	case "length":
		return errors.New("the answer was cut off, because it reached the limit on tokens; reasoning counts towards it")
	case "content_filter":
		return errors.New("the model or its provider refused to answer (content filter)")
	default:
		return fmt.Errorf("the model did not finish normally: finish_reason is %q", resp.FinishReason)
	}
	if strings.TrimSpace(resp.Content) == "" {
		return errors.New("the answer is empty")
	}
	return nil
}

// explain returns the message of an error that OpenRouter sent, in quotes, or ""
// if there was no error.
func (c *Client) explain(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var e struct {
		Message string `json:"message"`
	}
	text := string(raw)
	// If it does not look as we expect, show it as it is.
	if err := json.Unmarshal(raw, &e); err == nil && e.Message != "" {
		text = e.Message
	}
	text = c.withoutKey(text)
	const most = 300
	if runes := []rune(text); len(runes) > most {
		text = string(runes[:most]) + "..."
	}
	return fmt.Sprintf("%q", text)
}
