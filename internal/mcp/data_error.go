package mcp

import (
	"encoding/json"
	"errors"
)

// dataError is a tool error that carries data from the database, such as
// PostgreSQL's report of a failed statement, which can quote a cell (review
// AS5). The agent reads DeskDB's own text first, then the untrusted-data
// notice and the data, the same way as in a result: record content never
// becomes the tool's own words.
type dataError struct {
	msg  string
	data any
}

func (e *dataError) Error() string { return e.msg }

// DataError returns a tool error whose text is msg, followed by data marked
// as untrusted.
func DataError(msg string, data any) error { return &dataError{msg: msg, data: data} }

// dataErrorResult is the wire form of a dataError, or false when err is none.
func dataErrorResult(err error) (callResult, bool) {
	var de *dataError
	if !errors.As(err, &de) {
		return callResult{}, false
	}
	s := structured{Data: de.data}
	raw, merr := json.Marshal(s)
	if merr != nil {
		return errorResult(de.msg), true
	}
	return callResult{
		ResultType:        "complete",
		Content:           []contentItem{{Type: "text", Text: de.msg + "\n" + UntrustedNotice + "\n" + string(raw)}},
		StructuredContent: &s,
		IsError:           true,
	}, true
}
