package mcp

import (
	"encoding/json"
)

// Result is what a tool returns, built only with Rows, Object and Text so that
// every result has the same shape: structured content
// {data, truncated, nextCursor, hint} and a text copy of it. Record content
// appears only as values inside data.
//
// The builder is the one place where results are finished (the marking of
// untrusted content and the size caps of M6-A08 go into finish).
type Result struct {
	data      any
	truncated bool
	hint      string
	next      string
}

// Rows is a list of rows, such as records or tables.
func Rows(rows any) Result { return Result{data: rows} }

// Object is one object, such as the description of a base.
func Object(v any) Result { return Result{data: v} }

// Text is a plain sentence, for tools whose answer is a message.
func Text(s string) Result { return Result{data: s} }

// Truncated says that the result is not everything there is, and what to do
// to get the rest.
func (r Result) Truncated(hint string) Result {
	r.truncated = true
	r.hint = hint
	return r
}

// Next sets the cursor that continues after this result. A result with a
// cursor is truncated.
func (r Result) Next(cursor string) Result {
	r.next = cursor
	if cursor != "" {
		r.truncated = true
	}
	return r
}

// structured is the structured content of every result.
type structured struct {
	Data       any    `json:"data"`
	Truncated  bool   `json:"truncated"`
	NextCursor string `json:"nextCursor,omitempty"`
	Hint       string `json:"hint,omitempty"`
}

// callResult is the wire form of a tools/call result.
type callResult struct {
	ResultType        string         `json:"resultType"`
	Content           []contentItem  `json:"content"`
	StructuredContent *structured    `json:"structuredContent,omitempty"`
	IsError           bool           `json:"isError,omitempty"`
	Meta              map[string]any `json:"_meta,omitempty"`
}

type contentItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// finish turns a result into its wire form. M6-A08 adds the untrusted-data
// marking and the size cap here.
func (r Result) finish() (callResult, error) {
	s := structured{Data: r.data, Truncated: r.truncated, NextCursor: r.next, Hint: r.hint}
	if s.Data == nil {
		s.Data = []any{}
	}
	text, err := json.Marshal(s)
	if err != nil {
		return callResult{}, err
	}
	return callResult{
		ResultType:        "complete",
		Content:           []contentItem{{Type: "text", Text: string(text)}},
		StructuredContent: &s,
	}, nil
}

// errorResult is the wire form of a tool error: the agent is meant to read it
// and try again.
func errorResult(msg string) callResult {
	return callResult{ResultType: "complete", Content: []contentItem{{Type: "text", Text: msg}}, IsError: true}
}
