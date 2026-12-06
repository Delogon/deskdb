// Package nl turns a sentence into a filter or a formula (M6-A10).
//
// The model's answer is never run. It is parsed into the same structures a
// person would build by hand, then checked by the compilers DeskDB already
// has: the filter checker of the records service and formulas.Compile. An
// answer they refuse goes back to the model once with the error; a second
// refusal is shown to the person as plain text. Nothing is applied or saved
// here: the web app shows the suggestion and the person confirms it.
//
// What is sent is the table's field names, types, select options and field
// descriptions (as data, marked as such), the function reference for
// formulas, today's date and the sentence. Record values are sent only when an
// admin switched on sample values, and then at most five per field, never from
// a field the caller may not see and never from a personal field the
// workspace does not allow to go to the AI provider. Redaction of the AI
// layer applies to all of it. docs/AI.md describes this for people.
package nl

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/ai"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/tables"
)

// KeySamples is the instance setting that lets a request carry up to five
// example values per field. Off by default.
const KeySamples = "ai.nl_samples"

// DefineSettings declares the setting of this package.
func DefineSettings(s *settings.Store) {
	s.Define(settings.Def{
		Key: KeySamples, Kind: settings.KindBool, Default: false,
		Description: "Let the AI features that write a filter or a formula from a sentence also send up to five example values per field, so that the model sees how the data looks. Off: only field names, types and select options are sent. Redaction applies to the values, and fields people may not see and personal fields are never sampled.",
	})
}

// Options are the collaborators of the service.
type Options struct {
	AI       *ai.Service
	Tables   *tables.Service
	Records  *records.Service
	Settings *settings.Store
	// Now returns the current time. Nil: time.Now.
	Now func() time.Time
}

// Service answers the two endpoints.
type Service struct {
	ai       *ai.Service
	tables   *tables.Service
	records  *records.Service
	settings *settings.Store
	now      func() time.Time
}

// New creates the service. It makes no request.
func New(o Options) *Service {
	s := &Service{ai: o.AI, tables: o.Tables, records: o.Records, settings: o.Settings, now: o.Now}
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

// chatter is the part of *ai.Client the conversation needs.
type chatter interface {
	Chat(ctx context.Context, req ai.ChatRequest) (ai.ChatResponse, error)
}

// outcome is how a conversation with the model ended.
type outcome[T any] struct {
	Value T
	OK    bool
	// Repaired is true when the first answer was refused and the second one
	// passed.
	Repaired bool
	// Problem is why the last answer was refused, in words for a person.
	Problem string
	// Raw is the last answer, as text.
	Raw string
}

// converse asks the model and checks the answer with check, which returns the
// parsed value or a problem written for a person. A refused answer is sent
// back once, with the problem; a second refusal ends the conversation without
// a value. Errors of the AI layer (budget, provider) are returned as they are.
func converse[T any](ctx context.Context, c chatter, req ai.ChatRequest, check func(raw string) (T, string)) (outcome[T], error) {
	var out outcome[T]
	req.Messages = append([]ai.Message(nil), req.Messages...)
	for attempt := 0; attempt < 2; attempt++ {
		resp, err := c.Chat(ctx, req)
		raw := resp.Content
		var problem string
		switch {
		case errors.Is(err, ai.ErrBadAnswer):
			raw = ""
			problem = "The answer was not valid JSON in the requested format."
		case err != nil:
			return out, err
		default:
			var v T
			if v, problem = check(raw); problem == "" {
				return outcome[T]{Value: v, OK: true, Repaired: attempt == 1, Raw: raw}, nil
			}
		}
		out = outcome[T]{Problem: problem, Raw: raw}
		if raw != "" {
			req.Messages = append(req.Messages, ai.Message{Role: "assistant", Content: raw})
		}
		req.Messages = append(req.Messages, ai.Message{
			Role: "user",
			Content: "That answer was refused: " + problem +
				"\nAnswer again in the same JSON format and fix this problem. Keep what was right.",
		})
	}
	return out, nil
}

// maxSentence is the longest sentence or description accepted, in characters.
const maxSentence = 1000

func checkSentence(text string) (string, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", kernel.Invalid("Write what you want in a sentence.")
	}
	if len([]rune(trimmed)) > maxSentence {
		return "", kernel.Invalid("Keep it to 1000 characters.")
	}
	return trimmed, nil
}
