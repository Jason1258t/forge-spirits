package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTableCriteria(t *testing.T) {
	rule := `@check/v1 {"path":"out.tsv","tsv":[["batches","spent_mB","composition_verified"],["1","250","false"],["10","2500","false"]]}`
	checks, err := parseChecks([]string{"ordinary criterion", rule}, []string{"out.tsv"})
	if err != "" || len(checks) != 1 {
		t.Fatal(err)
	}
	good := "batches\tspent_mB\tcomposition_verified\n1\t250\tfalse\n10\t2500\tfalse\n"
	for name, tc := range map[string]struct{ input, detail string }{
		"accepted":              {good, ""},
		"repeated single batch": {strings.Replace(good, "2500", "250", 1), "row 3 column 2"},
		"wrong header":          {strings.Replace(good, "spent_mB", "spend_mB", 1), "row 1 column 2"},
		"extra row":             {good + "1\t250\tfalse\n", "row count"},
		"extra cell":            {strings.Replace(good, "2500", "2500\textra", 1), "row 3 width"},
		"truncated":             {strings.TrimSpace(good), "format"},
		"secret":                {strings.Replace(good, "2500", "sensitive", 1), "row 3 column 2"},
		"encoding":              {"\xff" + good, "format"},
		"BOM":                   {"\ufeff" + good, "format"},
		"CRLF":                  {strings.ReplaceAll(good, "\n", "\r\n"), "format"},
	} {
		got := checks[0].mismatch([]byte(tc.input))
		want := tc.detail
		if want != "" {
			want = "criterion 2 TSV " + want
		}
		if got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestJSONCriteria(t *testing.T) {
	checks, problem := parseChecks([]string{`@check/v1 {"path":"x","json":{"R":{"item":"lime"},"count":9007199254740993}}`}, []string{"x"})
	if problem != "" {
		t.Fatal(problem)
	}
	for i, data := range []string{
		`{ "count":9007199254740993, "R":{"item":"lime"} }`,
		`{"R":{"item":"lime"},"count":9007199254740992}`,
		`{"R":{"item":"ore","item":"lime"},"count":9007199254740993}`,
		`{"R":{"item":"lime"},"count":9007199254740993,"extra":false}`,
		`{"R":{"item":"lime"},"count":9007199254740993} {}`,
	} {
		if (checks[0].mismatch([]byte(data)) == "") != (i == 0) {
			t.Errorf("case %d", i)
		}
	}
}

func TestInvalidCriteriaBeforeLaunch(t *testing.T) {
	p := fixture(t)
	root := t.TempDir()
	rule := `@check/v1 {"path":"file.txt","json":{}}`
	for _, bad := range []string{
		"@check/v2 {}", "@check/v1", "@check/v1 null",
		`@check/v1 {"path":"file.txt","json":{},"command":"run"}`,
		`@check/v1 {"path":"../other","json":{}}`,
		`@check/v1 {"path":"file.txt","json":{},"tsv":[["a"],["b"]]}`,
		`@check/v1 {"path":"file.txt","path":"file.txt","json":{}}`,
		`@check/v1 {"path":"file.txt","tsv":[["x","x"],["1","2"]]}`,
		`@check/v1 {"path":"file.txt","tsv":[["x"],["1","2"]]}`,
		`@check/v1 {"path":"file.txt","tsv":[["x"],[null]]}`,
		"@check/v1 " + strings.Repeat(" ", 1024) + `{"path":"file.txt","json":{}}`,
	} {
		r := p.Execute(t.Context(), root, []byte("verified\n"), "ordinary", bad)
		if r.Reason != "criteria_invalid" || r.CheckFailure != "criterion 2 invalid" || r.SHA256 != "" {
			t.Fatal(r)
		}
	}
	if r := p.Execute(t.Context(), root, nil, rule, rule); r.Reason != "criteria_invalid" || r.CheckFailure != "criterion 2 invalid" {
		t.Fatal(r)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatal("unexpected checkout or harness invocation")
	}
}

func TestCriteriaApplyToExactChangedBlobs(t *testing.T) {
	p := fixture(t)
	p.Paths = append(p.Paths, "extra")
	rule := `@check/v1 {"path":"file.txt","tsv":[["verified"],["42"]]}`
	for _, tc := range []struct{ name, rule, data, want string }{
		{"valid", rule, "verified\n42\n", "passed"},
		{"wrong", rule, "verified\n43\n", "criteria_failed"},
		{"new only", strings.Replace(rule, `"path"`, `"new":true,"path"`, 1), "verified\n42\n", "criteria_failed"},
		{"other path", strings.Replace(rule, "file.txt", "extra", 1), "verified\n42\n", "criteria_failed"},
		{"extra file", rule, "verified\n42\n", "criteria_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := p
			if tc.name == "extra file" {
				q.Argv = []string{"/usr/bin/tee", "file.txt", "extra"}
			}
			dir := t.TempDir()
			r := q.Execute(t.Context(), dir, []byte(tc.data), tc.rule)
			if r.Reason != tc.want || r.SHA256 == "" || r.Tree == "" {
				t.Fatal(r)
			}
			if _, err := os.Stat(filepath.Join(dir, "result.patch")); err != nil {
				t.Fatal(err)
			}
			if tc.want == "passed" {
				if r.ChecksSHA256 != CriteriaDigest([]string{tc.rule}) || r.CheckFailure != "" {
					t.Fatal(r)
				}
			} else if r.ChecksSHA256 != "" || r.CheckFailure == "" || r.Seal != "" {
				t.Fatal(r)
			}
		})
	}
}

func TestCriteriaCheckEveryFile(t *testing.T) {
	p := fixture(t)
	p.Paths = append(p.Paths, "report.json")
	p.Argv = append(p.Argv, "report.json")
	rules := []string{
		`@check/v1 {"path":"report.json","new":true,"json":{"verified":true,"count":10}}`,
		"Ordinary text",
		`@check/v1 {"path":"file.txt","json":{"count":10,"verified":true}}`,
	}
	data := []byte("{\"verified\":true, \"count\":10}\n")
	ok := p.Execute(t.Context(), t.TempDir(), data, rules...)
	if ok.Reason != "passed" || ok.ChecksSHA256 != CriteriaDigest(rules) {
		t.Fatal(ok)
	}
	rules[1] = "Changed text"
	if CriteriaDigest(rules) == ok.ChecksSHA256 {
		t.Fatal("digest ignored human criteria")
	}
	rules[2] = strings.Replace(rules[2], "10", "20", 1)
	bad := p.Execute(t.Context(), t.TempDir(), data, rules...)
	if bad.Reason != "criteria_failed" || bad.CheckFailure != "criterion 3 JSON mismatch" || bad.ChecksSHA256 != "" {
		t.Fatal(bad)
	}
}
