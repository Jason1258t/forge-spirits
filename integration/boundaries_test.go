package main

import (
	"os/exec"
	"strings"
	"testing"
)

// Inspect the compiled dependency graph, including indirect imports through
// helpers. The shared Backend binary may wire local adapters in main, but
// HTTP handlers must remain independent of the selected TaskService.
func TestRuntimeBoundaries(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	for _, tc := range []struct {
		module, pattern string
		forbidden       []string
	}{
		{"contracts", "./...", nil},
		{"worker", ".", []string{"backend", "worker/internal/control", "worker/internal/bridge"}},
		{"worker", "./cmd/forge-spirits", []string{"backend"}},
		{"backend", ".", []string{"taskpg", "worker/tasksqlite", "worker/localstore", "worker/internal"}},
	} {
		t.Run(tc.module+"/"+tc.pattern, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "go", "list", "-mod=readonly", "-deps", "-f", "{{.ImportPath}}", tc.pattern)
			cmd.Dir = "../" + tc.module
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("go list: %v\n%s", err, out)
			}
			found := false
			for _, line := range strings.Fields(string(out)) {
				dep, ok := strings.CutPrefix(line, "forge.local/")
				if !ok {
					continue
				}
				if dep == tc.module || strings.HasPrefix(dep, tc.module+"/") {
					found = true
				}
				if tc.module == "contracts" && !strings.HasPrefix(dep, "contracts/") && dep != "contracts" {
					t.Errorf("contract depends on implementation %s", dep)
				}
				for _, root := range tc.forbidden {
					if dep == root || strings.HasPrefix(dep, root+"/") {
						t.Errorf("unexpected runtime dependency %s", dep)
					}
				}
			}
			if !found {
				t.Fatal("empty module graph")
			}
		})
	}
}
