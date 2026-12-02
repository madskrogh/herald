package judge_test

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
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
		var pkg listedPackage
		if err := dec.Decode(&pkg); err != nil {
			t.Fatalf("go list: %v", err)
		}
		listed = append(listed, pkg.path())
		if why := notAllowed(pkg, modCache); why != "" {
			t.Errorf("the run's binary holds %s, %s", pkg.path(), why)
		}
	}
	// So that the test can't pass on nothing.
	if !slices.Contains(listed, module+"/internal/e2e") {
		t.Fatalf("go list didn't list the harness's packages: %q", listed)
	}
}

// listedPackage is what go list says of a package.
type listedPackage struct {
	ImportPath, Dir string
	Standard        bool
	Module          *listedModule
}

type listedModule struct {
	Path    string
	Replace *struct{ Path string }
}

// path returns the package's import path. go list gives a package built for
// a test as "path [binary]".
func (p listedPackage) path() string {
	path, _, _ := strings.Cut(p.ImportPath, " ")
	return path
}

// notAllowed returns why the run's binary may not hold pkg, or "" if it may.
// modCache is where downloaded modules are.
func notAllowed(pkg listedPackage, modCache string) string {
	switch {
	case pkg.Standard:
	case pkg.Module == nil:
		return "of no module"
	case pkg.Module.Path == module:
		// The external tests and the test binary are path_test and path.test.
		if !slices.Contains(harness, strings.TrimSuffix(strings.TrimSuffix(pkg.path(), ".test"), "_test")) {
			return "which isn't one of the harness's packages"
		}
	case !slices.Contains(thirdParty, pkg.Module.Path):
		return "of " + pkg.Module.Path + ", which isn't an allowed module"
	case pkg.Module.Replace != nil:
		return "of " + pkg.Module.Path + ", which is replaced by " + pkg.Module.Replace.Path
	case !strings.HasPrefix(pkg.Dir, modCache+string(filepath.Separator)):
		return "from " + pkg.Dir + ", not from the module cache"
	}
	return ""
}

// TestNotAllowed shows that each kind of package the run's binary may not
// hold is reported, and that those it may aren't.
func TestNotAllowed(t *testing.T) {
	t.Parallel()
	const cache = "/cache"
	herald := &listedModule{Path: module}
	pgx := &listedModule{Path: "github.com/jackc/pgx/v5"}
	tests := []struct {
		name    string
		pkg     listedPackage
		allowed bool
	}{
		{"standard library", listedPackage{ImportPath: "fmt", Standard: true}, true},
		{"a harness package's test", listedPackage{ImportPath: module + "/internal/scenario/judge_test [x.test]", Module: herald}, true},
		{"an allowed module", listedPackage{ImportPath: pgx.Path, Dir: cache + "/pgx", Module: pgx}, true},
		{"Herald's spec", listedPackage{ImportPath: module + "/spec", Module: herald}, false},
		{"Herald's signing", listedPackage{ImportPath: module + "/internal/signing", Module: herald}, false},
		{"no module", listedPackage{ImportPath: "x"}, false},
		{"another module", listedPackage{ImportPath: "example.com/x", Dir: cache + "/x", Module: &listedModule{Path: "example.com/x"}}, false},
		{"a replaced module", listedPackage{ImportPath: pgx.Path, Dir: cache + "/fork", Module: &listedModule{Path: pgx.Path, Replace: &struct{ Path string }{"example.com/fork"}}}, false},
		{"a vendored module", listedPackage{ImportPath: pgx.Path, Dir: "/checkout/vendor/pgx", Module: pgx}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if why := notAllowed(tt.pkg, cache); (why == "") != tt.allowed {
				t.Errorf("notAllowed = %q, want allowed %t", why, tt.allowed)
			}
		})
	}
}
