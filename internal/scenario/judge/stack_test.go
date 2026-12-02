package judge_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestScenarioNeedsAStackWhenRequired runs TestScenario in this binary with
// no stack in its environment. Plain go test skips it; the scripts that run
// the scenario pass -require-stack, so that settings that went missing fail
// the run instead of passing it as skipped.
func TestScenarioNeedsAStackWhenRequired(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		args  []string
		fails bool
		want  string
	}{
		{name: "not required", want: "--- SKIP: TestScenario"},
		{name: "required", args: []string{"-require-stack"}, fails: true, want: "--- FAIL: TestScenario"},
		{name: "required in short mode", args: []string{"-require-stack", "-test.short"}, fails: true, want: "--- FAIL: TestScenario"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			args := append([]string{"-test.run", "^TestScenario$", "-test.v"}, tt.args...)
			cmd := exec.CommandContext(t.Context(), os.Args[0], args...)
			for _, kv := range os.Environ() {
				if !strings.HasPrefix(kv, "HERALD_") {
					cmd.Env = append(cmd.Env, kv)
				}
			}
			out, err := cmd.CombinedOutput()
			if failed := err != nil; failed != tt.fails {
				t.Errorf("err = %v, want failure %t\n%s", err, tt.fails, out)
			}
			if !strings.Contains(string(out), tt.want) {
				t.Errorf("output lacks %q:\n%s", tt.want, out)
			}
		})
	}
}
