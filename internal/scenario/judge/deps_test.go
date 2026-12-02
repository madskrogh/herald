package judge_test

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const module = "github.com/madskrogh/herald"

// harness are Herald's module's packages that the scenario run's binary may
// hold. Each is a judge file, but for the rest of internal/e2e
// (docs/testing.md, "Check changes").
var harness = []string{
	module + "/internal/e2e",
	module + "/internal/e2e/e2edb",
	module + "/internal/endpointtest",
	module + "/internal/scenario",
	module + "/internal/scenario/judge",
	module + "/internal/spanschema",
	module + "/internal/spec",
}

// thirdParty are the modules outside the standard library that the run's
// binary may hold packages of.
var thirdParty = []string{
	"github.com/jackc/pgpassfile",
	"github.com/jackc/pgservicefile",
	"github.com/jackc/pgx/v5",
	"github.com/jackc/puddle/v2",
	"golang.org/x/sync",
	"golang.org/x/text",
}

// TestRunBinaryHoldsOnlyTheHarness checks that the scenario run's binary
// holds none of Herald's code, whose init() could loosen a check, and which
// would let a check grade the code by its own logic (ADR 0007's "The
// harness"). It may hold the standard library, the harness's packages, and
// the third-party modules the harness uses, each as downloaded: one replaced
// in go.mod, or vendored, is code of the checkout's under an allowed name.
func TestRunBinaryHoldsOnlyTheHarness(t *testing.T) {
	t.Parallel()

	goOutput := func(args ...string) []byte {
		out, err := exec.CommandContext(t.Context(), "go", args...).Output()
		if err != nil {
			t.Fatalf("go %s: %v", strings.Join(args, " "), err)
		}
		return out
	}
	modCache := strings.TrimSpace(string(goOutput("env", "GOMODCACHE")))
	// -race, as the scripts build the binary: a file built only with the race
	// detector is in it too.
	out := goOutput("list", "-race", "-deps", "-test", "-json=ImportPath,Standard,Dir,Module", ".")
	var listed []string
	for dec := json.NewDecoder(bytes.NewReader(out)); dec.More(); {
		var pkg struct {
			ImportPath, Dir string
			Standard        bool
			Module          *struct {
				Path    string
				Replace *struct{ Path string }
			}
		}
		if err := dec.Decode(&pkg); err != nil {
			t.Fatalf("go list: %v", err)
		}
		// A package built for a test is listed as "path [binary]", and the
		// external tests and the binary as path_test and path.test.
		path, _, _ := strings.Cut(pkg.ImportPath, " ")
		listed = append(listed, path)
		switch {
		case pkg.Standard:
		case pkg.Module == nil:
			t.Errorf("the run's binary holds %s, of no module", path)
		case pkg.Module.Path == module:
			if !slices.Contains(harness, strings.TrimSuffix(strings.TrimSuffix(path, ".test"), "_test")) {
				t.Errorf("the run's binary holds %s, which isn't one of the harness's packages", path)
			}
		case !slices.Contains(thirdParty, pkg.Module.Path):
			t.Errorf("the run's binary holds %s, of %s, which isn't an allowed module", path, pkg.Module.Path)
		case pkg.Module.Replace != nil:
			t.Errorf("the run's binary holds %s, of %s, which is replaced by %s", path, pkg.Module.Path, pkg.Module.Replace.Path)
		case !strings.HasPrefix(pkg.Dir, modCache):
			t.Errorf("the run's binary holds %s from %s, not from the module cache", path, pkg.Dir)
		}
	}
	// So that the test can't pass on nothing.
	if !slices.Contains(listed, module+"/internal/e2e") {
		t.Fatalf("go list didn't list the harness's packages: %q", listed)
	}
}
