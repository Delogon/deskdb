package nl

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/ai"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// FilterSuggestionRequest is a sentence to turn into a filter.
type FilterSuggestionRequest struct {
	Sentence string `json:"sentence" minLength:"1" maxLength:"1000" doc:"What the person wants to see, in everyday language."`
}

// FormulaSuggestionRequest is a description to turn into a formula.
type FormulaSuggestionRequest struct {
	Description string     `json:"description" minLength:"1" maxLength:"1000" doc:"The calculation, in everyday language."`
	FieldID     *uuid.UUID `json:"fieldId,omitempty" doc:"The formula field being edited, if it exists yet. It is left out of the fields the formula may name."`
}

// SuggestionNotice is what a feature sends, for the notice the person reads
// before the first use.
type SuggestionNotice struct {
	// Available is false when AI cannot be used here (off, not set up, not
	// opted in or over budget); Reason then says why and the rest is empty.
	// The answer is still 200, so a client that only probes logs no error.
	Available bool     `json:"available" doc:"Whether the feature can be used on this table now."`
	Reason    string   `json:"reason,omitempty" doc:"Why the feature cannot be used, when available is false."`
	Sends     []string `json:"sends" doc:"What leaves the instance, where it goes and how it is redacted, one line each."`
	Model     string   `json:"model" doc:"The model that answers."`
	// WorkspaceID names the workspace the notice is for: the first use is
	// acknowledged once per workspace.
	WorkspaceID uuid.UUID `json:"workspaceId"`
}

type filterInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    FilterSuggestionRequest
}

type formulaInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    FormulaSuggestionRequest
}

type previewInput struct {
	TableID uuid.UUID `path:"tableId"`
	Feature string    `query:"feature" enum:"filter,formula" doc:"The feature to preview."`
}

type filterOutput struct{ Body FilterSuggestion }
type formulaOutput struct{ Body FormulaSuggestion }
type previewOutput struct{ Body SuggestionNotice }

// Register mounts the endpoints.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix
	tag := []string{"AI"}

	filter := httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/ai/filter", "suggestFilter",
		"Turn a sentence into a filter for the table. The filter is a suggestion: nothing is applied or saved")
	filter.Tags = tag
	httpx.Register(srv, filter, auth.Protected(s.suggestFilter))

	formula := httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/ai/formula", "suggestFormula",
		"Turn a description into formula text for the table. The formula is a suggestion: nothing is saved")
	formula.Tags = tag
	httpx.Register(srv, formula, auth.Protected(s.suggestFormula))

	preview := httpx.ProtectedOperation(http.MethodGet, p+"/tables/{tableId}/ai/preview", "previewTableAI",
		"What a feature would send to the AI provider for this table, without sending anything")
	preview.Tags = tag
	httpx.Register(srv, preview, auth.Protected(s.preview))
}

func (s *Service) suggestFilter(ctx context.Context, in *filterInput, actor auth.Actor) (*filterOutput, error) {
	res, err := s.Filter(ctx, actor, in.TableID, in.Body.Sentence)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &filterOutput{Body: res}, nil
}

func (s *Service) suggestFormula(ctx context.Context, in *formulaInput, actor auth.Actor) (*formulaOutput, error) {
	fieldID := uuid.Nil
	if in.Body.FieldID != nil {
		fieldID = *in.Body.FieldID
	}
	res, err := s.Formula(ctx, actor, in.TableID, fieldID, in.Body.Description)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &formulaOutput{Body: res}, nil
}

// preview answers with the lines of Client.Describe for the feature: what is
// sent, where, and whether redaction applies. It checks what a real call
// checks, so a person without AI gets the same problem.
func (s *Service) preview(ctx context.Context, in *previewInput, actor auth.Actor) (*previewOutput, error) {
	feature := ai.Feature(in.Feature)
	if feature != ai.FeatureFilter && feature != ai.FeatureFormula {
		return nil, httpx.Err(kernel.Invalid("Choose filter or formula."))
	}
	t, cl, err := s.load(ctx, actor, in.TableID, feature)
	if ai.IsProblem(err) {
		return &previewOutput{Body: SuggestionNotice{Reason: err.Error(), Sends: []string{}}}, nil
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	on, err := s.settings.Bool(ctx, KeySamples)
	if err != nil {
		return nil, httpx.Err(err)
	}
	cl = cl.Sends(sendsLines(feature, on)...)
	return &previewOutput{Body: SuggestionNotice{Available: true, Sends: cl.Describe(), Model: cl.Model(), WorkspaceID: t.WorkspaceID}}, nil
}
