package memory

import (
	"fmt"
	"strings"
)

type diffOp struct {
	kind byte // ' ' context, '-' removed, '+' added
	line string
}

// lineDiff returns a deterministic unified-ish, line-based diff between
// current and proposed. It is used only for stale-revision diagnostics.
func lineDiff(current, proposed string) string {
	a := splitDiffLines(current)
	b := splitDiffLines(proposed)
	ops := lcsDiffOps(a, b)

	hasChange := false
	for _, op := range ops {
		if op.kind != ' ' {
			hasChange = true
			break
		}
	}
	if !hasChange {
		return ""
	}

	changeIdx := make([]int, 0)
	for i, op := range ops {
		if op.kind != ' ' {
			changeIdx = append(changeIdx, i)
		}
	}
	const context = 3
	var out strings.Builder
	out.WriteString("--- current\n+++ proposed\n")

	type hunk struct{ start, end int }
	hunks := make([]hunk, 0)
	startChange := changeIdx[0]
	endChange := changeIdx[0]
	flush := func(sc, ec int) {
		start := sc - context
		if start < 0 {
			start = 0
		}
		end := ec + context
		if end >= len(ops) {
			end = len(ops) - 1
		}
		hunks = append(hunks, hunk{start: start, end: end})
	}
	for _, idx := range changeIdx[1:] {
		if idx <= endChange+2*context {
			endChange = idx
			continue
		}
		flush(startChange, endChange)
		startChange = idx
		endChange = idx
	}
	flush(startChange, endChange)

	for _, h := range hunks {
		oldBefore, newBefore := 0, 0
		for _, op := range ops[:h.start] {
			if op.kind != '+' {
				oldBefore++
			}
			if op.kind != '-' {
				newBefore++
			}
		}
		oldCount, newCount := 0, 0
		for _, op := range ops[h.start : h.end+1] {
			if op.kind != '+' {
				oldCount++
			}
			if op.kind != '-' {
				newCount++
			}
		}
		fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", oldBefore+1, oldCount, newBefore+1, newCount)
		for _, op := range ops[h.start : h.end+1] {
			out.WriteByte(op.kind)
			out.WriteString(op.line)
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func splitDiffLines(s string) []string {
	if s == "" {
		return []string{}
	}
	normalized := strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Split(normalized, "\n")
}

func lcsDiffOps(a, b []string) []diffOp {
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	ops := make([]diffOp, 0, n+m)
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			ops = append(ops, diffOp{kind: ' ', line: a[i]})
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			ops = append(ops, diffOp{kind: '-', line: a[i]})
			i++
		default:
			ops = append(ops, diffOp{kind: '+', line: b[j]})
			j++
		}
	}
	for i < n {
		ops = append(ops, diffOp{kind: '-', line: a[i]})
		i++
	}
	for j < m {
		ops = append(ops, diffOp{kind: '+', line: b[j]})
		j++
	}
	return ops
}
