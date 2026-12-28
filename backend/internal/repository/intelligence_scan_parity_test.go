package repository

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// repoSource reads intelligence_repo.go once per process for parity checks.
var repoSourceCache string

func repoSource(t *testing.T) string {
	t.Helper()
	if repoSourceCache == "" {
		data, err := os.ReadFile("intelligence_repo.go")
		require.NoError(t, err)
		repoSourceCache = string(data)
	}
	return repoSourceCache
}

// funcBody slices the source from the given function signature to the next top-level func.
func funcBody(src, sig string) string {
	i := strings.Index(src, sig)
	if i < 0 {
		return ""
	}
	rest := src[i:]
	j := strings.Index(rest[1:], "\nfunc ")
	if j < 0 {
		return rest
	}
	return rest[:j+1]
}

// topLevelSplit splits a comma-separated column list respecting parentheses and quotes.
func topLevelSplit(s string) []string {
	var out []string
	depth := 0
	cur := strings.Builder{}
	inSingle, inBack := false, false
	for _, r := range s {
		switch {
		case inSingle:
			if r == '\'' {
				inSingle = false
			}
		case inBack:
			if r == '`' {
				inBack = false
			}
		case r == '\'':
			inSingle = true
		case r == '`':
			inBack = true
		case r == '(':
			depth++
		case r == ')':
			depth--
		case r == ',' && depth == 0:
			out = append(out, cur.String())
			cur.Reset()
			continue
		}
		_, _ = cur.WriteRune(r)
	}
	if strings.TrimSpace(cur.String()) != "" {
		out = append(out, cur.String())
	}
	return out
}

// selectColumnCount counts the top-level columns selected by the first SQL literal
// (or resolved const) inside body after the SELECT keyword, skipping DISTINCT ON (...).
func selectColumnCount(t *testing.T, body string) int {
	t.Helper()
	start := strings.Index(body, "SELECT ")
	require.GreaterOrEqual(t, start, 0, "no SELECT in body fragment")
	after := body[start+len("SELECT "):]
	if strings.HasPrefix(after, "DISTINCT ON ") {
		open := strings.Index(after, "(")
		require.GreaterOrEqual(t, open, 0)
		depth, idx := 0, -1
		for k := open; k < len(after); k++ {
			if after[k] == '(' {
				depth++
			} else if after[k] == ')' {
				depth--
				if depth == 0 {
					idx = k
					break
				}
			}
		}
		require.Greater(t, idx, 0)
		after = after[idx+1:]
	}
	from := -1
	depth := 0
	for k := 0; k+5 < len(after); k++ {
		switch after[k] {
		case '(':
			depth++
		case ')':
			depth--
		case 'F', 'f':
			if depth == 0 && strings.HasPrefix(after[k:], "FROM ") && k > 0 {
				prev := after[k-1]
				if prev == ' ' || prev == '\n' || prev == '\t' {
					from = k
				}
			}
		}
		if from >= 0 {
			break
		}
	}
	require.Greater(t, from, 0, "no FROM clause found")
	cols := topLevelSplit(after[:from])
	count := 0
	for _, c := range cols {
		if strings.TrimSpace(c) != "" {
			count++
		}
	}
	return count
}

// scanDestCount counts the & destinations in the first rows.Scan(...) call of body;
// when the body delegates to a shared scanner, count that scanner's destinations instead.
func scanDestCount(t *testing.T, src, body string) int {
	t.Helper()
	if i := strings.Index(body, ".Scan("); i >= 0 {
		block := body[i+len(".Scan("):]
		depth := 1
		for k := 0; k < len(block); k++ {
			if block[k] == '(' {
				depth++
			} else if block[k] == ')' {
				depth--
				if depth == 0 {
					block = block[:k]
					break
				}
			}
		}
		return strings.Count(block, "&")
	}
	if strings.Contains(body, "scanIntelligenceProbeRun(") {
		helper := funcBody(src, "func scanIntelligenceProbeRun(")
		require.NotEmpty(t, helper)
		return scanDestCount(t, src, helper)
	}
	if strings.Contains(body, "scanIntelligenceTarget(") {
		helper := funcBody(src, "func scanIntelligenceTarget(")
		require.NotEmpty(t, helper)
		return scanDestCount(t, src, helper)
	}
	if strings.Contains(body, "scanIntelligenceAuditResult(") {
		helper := funcBody(src, "func scanIntelligenceAuditResult(")
		require.NotEmpty(t, helper)
		return scanDestCount(t, src, helper)
	}
	if strings.Contains(body, "scanIntelligenceAuditJob(") {
		helper := funcBody(src, "func scanIntelligenceAuditJob(")
		require.NotEmpty(t, helper)
		return scanDestCount(t, src, helper)
	}
	t.Fatalf("no Scan destinations found")
	return 0
}

// sqlLiteralFor returns the SQL text used by the repository method with the given name,
// resolving const references such as intelligenceTargetSelect.
func sqlLiteralFor(t *testing.T, src, body string) string {
	t.Helper()
	i := strings.Index(body, "QueryContext(ctx, ")
	if i < 0 {
		i = strings.Index(body, "QueryRowContext(ctx, ")
	}
	require.GreaterOrEqual(t, i, 0)
	after := body[i:]
	after = after[strings.Index(after, "(ctx, ")+len("(ctx, "):]
	if !strings.HasPrefix(after, "`") {
		m := regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*`).FindString(after)
		constName := m
		def := "const " + constName + " = `"
		j := strings.Index(src, def)
		require.GreaterOrEqual(t, j, 0, "const %s not found", constName)
		rest := src[j+len(def):]
		end := strings.Index(rest, "`")
		require.Greater(t, end, 0)
		return rest[:end]
	}
	rest := after[1:]
	end := strings.Index(rest, "`")
	require.Greater(t, end, 0)
	return rest[:end]
}

// TestIntelligenceScanParity locks SELECT column counts against Scan destination
// counts for every probe/status query used by buildStatus (the v1.1.5 incident:
// GetLatestIntelligenceProbeRuns selected 14 columns but scanned 13).
func TestIntelligenceScanParity(t *testing.T) {
	src := repoSource(t)
	targets := []string{
		"func (r *intelligenceRepository) GetLatestIntelligenceProbeRuns(",
		"func (r *intelligenceRepository) GetLatestIntelligenceProbeRun(",
		"func (r *intelligenceRepository) ListRecentIntelligenceProbeRuns(",
		"func (r *intelligenceRepository) ListIntelligenceStatusProbeRuns(",
		"func (r *intelligenceRepository) CountIntelligenceProbeDayStatsBatch(",
		"func (r *intelligenceRepository) GetLatestIntelligenceAnimationArtifacts(",
		"func (r *intelligenceRepository) GetLatestIntelligenceAuditResults(",
		"func (r *intelligenceRepository) GetLatestIntelligenceAuditJobs(",
		"func (r *intelligenceRepository) CacheRatesIntelligence24h(",
		"func (r *intelligenceRepository) ListIntelligenceTargets(",
		"func (r *intelligenceRepository) GetIntelligenceTarget(",
	}
	for _, sig := range targets {
		body := funcBody(src, sig)
		require.NotEmpty(t, body, "missing %s", sig)
		sqlText := sqlLiteralFor(t, src, body)
		cols := selectColumnCount(t, sqlText)
		dests := scanDestCount(t, src, body)
		require.Equal(t, dests, cols, fmt.Sprintf("%s: %d selected columns vs %d scan destinations", sig, cols, dests))
	}
}

// TestGetLatestIntelligenceProbeRunsScansDetectionID drives the buggy query through
// sqlmock: a correct 14-column row populates DetectionID, while a 13-column row
// (the pre-fix shape) must surface a scan error instead of silently succeeding.
func TestGetLatestIntelligenceProbeRunsScansDetectionID(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := &intelligenceRepository{db: db}
	ctx := context.Background()
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)

	runColumns := []string{
		"id", "target_id", "group_id", "model", "kind", "question_id", "question_prompt", "outcome",
		"error_kind", "error_message", "first_token_ms", "duration_ms", "detection_id", "created_at",
	}
	mock.ExpectQuery(`(?s)SELECT DISTINCT ON \(r\.target_id\).*ORDER BY r\.target_id, r\.created_at DESC, r\.id DESC`).
		WillReturnRows(sqlmock.NewRows(runColumns).AddRow(
			int64(9), int64(1), int64(5), "gpt-x", "animation", "q1", "prompt", "pass",
			"", "", int64(900), int64(120), int64(77), now))
	got, err := repo.GetLatestIntelligenceProbeRuns(ctx, []int64{1}, "animation")
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, int64(77), got[1].DetectionID)
	require.NotNil(t, got[1].FirstTokenMs)
	require.Equal(t, 900, *got[1].FirstTokenMs)

	// Pre-fix shape: one column fewer than Scan expects must error out.
	mock.ExpectQuery(`(?s)SELECT DISTINCT ON \(r\.target_id\).*ORDER BY r\.target_id, r\.created_at DESC, r\.id DESC`).
		WillReturnRows(sqlmock.NewRows(runColumns[:len(runColumns)-1]).AddRow(
			int64(9), int64(1), int64(5), "gpt-x", "animation", "q1", "prompt", "pass",
			"", "", nil, int64(120), int64(77)))
	_, err = repo.GetLatestIntelligenceProbeRuns(ctx, []int64{1}, "animation")
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
