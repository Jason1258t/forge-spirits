package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"forge.local/worker/strictjson"
)

// A check is data from the claimed revision, never an executable or a path
// supplied by the Contractor. Only pinned, explicitly allowed outputs qualify.
type fileCheck struct {
	path     string
	index    int
	create   bool
	table    [][]string
	document any
}

func IsCheck(line string) bool {
	s := strings.ToLower(strings.TrimSpace(line))
	return s == "@check" || strings.HasPrefix(s, "@check/") || strings.HasPrefix(s, "@check ")
}

// CriteriaDigest is empty for legacy tasks. Bind the entire ordered criteria
// list (including ordinary criteria) to the immutable verification report.
func CriteriaDigest(criteria []string) string {
	if !slices.ContainsFunc(criteria, IsCheck) {
		return ""
	}
	raw, _ := json.Marshal(criteria)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func parseChecks(criteria, allowed []string) ([]fileCheck, string) {
	var checks []fileCheck
	for i, line := range criteria {
		if !IsCheck(line) {
			continue
		}
		invalid := fmt.Sprintf("criterion %d invalid", i+1)
		data, ok := strings.CutPrefix(strings.TrimSpace(line), "@check/v1 ")
		var fields map[string]json.RawMessage
		if !ok || len(checks) >= 32 || utf8.RuneCountInString(line) > 1024 || strictjson.Decode([]byte(data), &fields) != nil {
			return nil, invalid
		}
		c := fileCheck{index: i + 1}
		if json.Unmarshal(fields["path"], &c.path) != nil || !slices.Contains(allowed, c.path) {
			return nil, invalid
		}
		delete(fields, "path")
		if value, ok := fields["new"]; ok {
			if string(value) != "true" && string(value) != "false" {
				return nil, invalid
			}
			c.create = string(value) == "true"
			delete(fields, "new")
		}
		if len(fields) != 1 || slices.ContainsFunc(checks, func(prev fileCheck) bool { return prev.path == c.path }) {
			return nil, invalid
		}
		switch {
		case fields["tsv"] != nil:
			var rows [][]any
			if json.Unmarshal(fields["tsv"], &rows) != nil || len(rows) < 2 || len(rows[0]) == 0 {
				return nil, invalid
			}
			for n, row := range rows {
				if len(row) != len(rows[0]) {
					return nil, invalid
				}
				var cells []string
				for _, v := range row {
					cell, ok := v.(string)
					if !ok || strings.ContainsAny(cell, "\x00\r\n\t\ufeff") || n == 0 && (strings.TrimSpace(cell) == "" || slices.Contains(cells, cell)) {
						return nil, invalid
					}
					cells = append(cells, cell)
				}
				c.table = append(c.table, cells)
			}
		case fields["json"] != nil:
			var err error
			if c.document, err = decodeDocument(fields["json"]); err != nil {
				return nil, invalid
			}
		default:
			return nil, invalid
		}
		checks = append(checks, c)
	}
	return checks, ""
}

func decodeDocument(raw []byte) (any, error) {
	// Preserve number tokens, including integers larger than float64 precision.
	var checked json.RawMessage
	if err := strictjson.Decode(raw, &checked); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(checked))
	decoder.UseNumber()
	var value any
	err := decoder.Decode(&value)
	return value, err
}

// Diagnostics contain coordinates only. Do not copy task data or file bytes
// into the journal, even when the expected or actual value is malformed.
func (c fileCheck) mismatch(raw []byte) string {
	prefix := fmt.Sprintf("criterion %d", c.index)
	if c.table == nil {
		got, err := decodeDocument(raw)
		if err != nil || !reflect.DeepEqual(got, c.document) {
			return prefix + " JSON mismatch"
		}
		return ""
	}
	if len(raw) > strictjson.MaxBytes || !utf8.Valid(raw) || !bytes.HasSuffix(raw, []byte("\n")) || bytes.ContainsAny(raw, "\x00\r\ufeff") {
		return prefix + " TSV format"
	}
	lines := strings.SplitN(string(raw[:len(raw)-1]), "\n", len(c.table)+1)
	if len(lines) != len(c.table) {
		return prefix + " TSV row count"
	}
	for i, want := range c.table {
		got := strings.SplitN(lines[i], "\t", len(want)+1)
		if len(got) != len(want) {
			return fmt.Sprintf("%s TSV row %d width", prefix, i+1)
		}
		for j, cell := range want {
			if got[j] != cell {
				return fmt.Sprintf("%s TSV row %d column %d", prefix, i+1, j+1)
			}
		}
	}
	return ""
}

func (v checkout) checkFiles(ctx context.Context, checks []fileCheck, base, tree string, changed []string) string {
	if len(checks) != len(changed) {
		return "unexpected changed file count"
	}
	for _, c := range checks {
		if !slices.Contains(changed, c.path) {
			return fmt.Sprintf("criterion %d missing change", c.index)
		}
		if c.create {
			prior, err := v.git(ctx, nil, "--literal-pathspecs", "ls-tree", "-z", base, "--", c.path)
			if err != nil || len(prior) != 0 {
				return fmt.Sprintf("criterion %d expected new file", c.index)
			}
		}
		// Inspect the exact Git object, independent of filters or later filesystem edits.
		raw, err := v.git(ctx, nil, "cat-file", "blob", tree+":"+c.path)
		if err != nil {
			return fmt.Sprintf("criterion %d missing blob", c.index)
		}
		if problem := c.mismatch(raw); problem != "" {
			return problem
		}
	}
	return ""
}
