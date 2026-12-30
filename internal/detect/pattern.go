package detect

import (
	"regexp"
	"sync"
)

// pattern compiles an expression when it is first used. Together they take
// about 2 MB, which a server that detects nothing at the moment does not need.
func pattern(expr string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(expr) })
}
