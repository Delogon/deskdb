package records

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// AggregateGroupBy is one group-by entry of the aggregate endpoint. With a
// bucket the field must hold a date or a time (M7 contract, section 11).
type AggregateGroupBy struct {
	FieldID  uuid.UUID `json:"fieldId"`
	Bucket   string    `json:"bucket,omitempty" enum:"minute,hour,day,week,month,quarter,year" doc:"Group a date or time field by this span. Weeks start on Monday."`
	TimeZone string    `json:"timeZone,omitempty" maxLength:"64" doc:"IANA name such as Europe/Berlin; the workspace's time zone when left out. Spans start at local midnight, also on days the clocks change."`
	Fill     bool      `json:"fill,omitempty" doc:"Add the empty buckets between the first and the last bucket that holds records, with count 0 and empty metrics. Needs the bucket to be the only group field."`
}

// AggregateMetricQuery is one number computed for every group.
type AggregateMetricQuery struct {
	Operator string    `json:"operator" enum:"count,sum,average,min,max"`
	FieldID  uuid.UUID `json:"fieldId,omitempty" doc:"Not used by count."`
}

// AggregateQuery is the body of the aggregate endpoint.
type AggregateQuery struct {
	GroupBy []AggregateGroupBy     `json:"groupBy,omitempty" maxItems:"2"`
	Metrics []AggregateMetricQuery `json:"metrics,omitempty" maxItems:"10"`
	Filter  *api.Filter            `json:"filter,omitempty"`
	Search  string                 `json:"search,omitempty" maxLength:"200"`
	Limit   int                    `json:"limit,omitempty" minimum:"0" maximum:"2000" doc:"Groups to return. Without a bucket the biggest come first, at most 1,000; with a bucket they come in time order, at most 2,000, and an answer with more is refused."`
}

// AggregateGroupAnswer is one group of an aggregate answer.
type AggregateGroupAnswer struct {
	Values  []any `json:"values" doc:"One value per group field; a bucket is its start as an instant (date and time fields) or a day (date fields)."`
	Count   int64 `json:"count"`
	Metrics []any `json:"metrics" doc:"In the order of the request."`
	// CountHidden is set, with a zero count and empty metrics, for a small
	// group when a personal field in a reduced form is used (M6-A20).
	CountHidden bool `json:"countHidden,omitempty"`
}

// AggregateAnswer is the body of the aggregate answer.
type AggregateAnswer struct {
	Groups    []AggregateGroupAnswer `json:"groups"`
	Truncated bool                   `json:"truncated"`
	// Source is "summary" when a summary table of the table gave the answer, exactly as the records would (M7-D14).
	Source string `json:"source,omitempty" enum:"summary"`
}

// Spec turns the request into the service's specification.
func (q AggregateQuery) Spec() AggregateSpec {
	spec := AggregateSpec{Filter: q.Filter, Search: q.Search, Limit: q.Limit}
	for _, g := range q.GroupBy {
		spec.GroupFields = append(spec.GroupFields, g.FieldID)
		spec.Buckets = append(spec.Buckets, GroupBucket{Unit: g.Bucket, TimeZone: g.TimeZone, Fill: g.Fill})
	}
	for _, m := range q.Metrics {
		spec.Metrics = append(spec.Metrics, AggregateMetric(m))
	}
	return spec
}

// Answer turns a result into the answer's body.
func (r AggregateResult) Answer() AggregateAnswer {
	out := AggregateAnswer{Groups: make([]AggregateGroupAnswer, 0, len(r.Groups)), Truncated: r.Truncated, Source: r.Source}
	for _, g := range r.Groups {
		out.Groups = append(out.Groups, AggregateGroupAnswer(g))
	}
	return out
}

type aggregateInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    AggregateQuery
}

type aggregateOutput struct {
	Body AggregateAnswer
}

func (s *Service) registerAggregate(srv *httpx.Server) {
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPost, httpx.APIPrefix+"/tables/{tableId}/records/aggregate", "aggregateRecords",
			"Count and total the filtered record set in groups, optionally in time buckets"),
		auth.Protected(s.aggregateHandler))
}

func (s *Service) aggregateHandler(ctx context.Context, input *aggregateInput, actor auth.Actor) (*aggregateOutput, error) {
	got, err := s.Aggregate(ctx, actor, input.TableID, input.Body.Spec())
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &aggregateOutput{Body: got.Answer()}, nil
}
