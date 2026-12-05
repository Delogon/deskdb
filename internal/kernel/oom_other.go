//go:build !linux

package kernel

// RaiseOOMScoreAdj does nothing outside Linux, which has no oom_score_adj.
func RaiseOOMScoreAdj(target int) (old, now int, changed bool, err error) {
	return 0, 0, false, nil
}
