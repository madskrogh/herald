package scripts

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestChecksApart runs checks-apart.sh on a branch whose commits change
// files, and checks whether it fails and which files it names.
func TestChecksApart(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// existing are committed on main before the branch starts, for a
		// change to modify, rename or delete.
		existing []string
		// change runs in the branch's checkout, before its commit.
		change func(t *testing.T, dir string)
		fails  bool
		// output holds what the output must hold, each in order.
		output []string
	}{
		{
			name: "a judge file and a judged file",
			change: func(t *testing.T, dir string) {
				write(t, dir, "internal/scenario/margins.go", "internal/delivery/worker.go")
			},
			fails: true,
			output: []string{
				"judge files:\n  internal/scenario/margins.go\n",
				"judged files:\n  internal/delivery/worker.go\n",
			},
		},
		{
			// Both only judge: neither can loosen what judges a change to
			// Herald.
			name: "agent setup and a judge file",
			change: func(t *testing.T, dir string) {
				write(t, dir, ".claude/hooks/agent-comment.sh", "internal/scenario/edge.go")
			},
		},
		{
			// A workflow can drop the job that would fail the change beside
			// it.
			name: "a workflow and a judged file",
			change: func(t *testing.T, dir string) {
				write(t, dir, ".github/workflows/ci.yml", "internal/delivery/worker.go")
			},
			fails: true,
			output: []string{
				"judge files:\n  .github/workflows/ci.yml\n",
				"judged files:\n  internal/delivery/worker.go\n",
			},
		},
		{
			// Every file of the package is built into the run's binary,
			// where an init() can loosen a margin.
			name: "the traffic reader and a judged file",
			change: func(t *testing.T, dir string) {
				write(t, dir, "internal/scenario/traffic.go", "internal/delivery/worker.go")
			},
			fails: true,
			output: []string{
				"judge files:\n  internal/scenario/traffic.go\n",
				"judged files:\n  internal/delivery/worker.go\n",
			},
		},
		{
			// A checker's unit test can't make the scenario pass: a span
			// schema change breaks its fixtures, and they change with it.
			name: "a checker test and a judged file",
			change: func(t *testing.T, dir string) {
				write(t, dir, "internal/scenario/spans_test.go", "spec/span-schema.md")
			},
		},
		{
			// Fewer columns the harness may read is a tighter check.
			name:     "a removal-only column-list diff and a judged file",
			existing: []string{"spec/postgres-columns.md"},
			change: func(t *testing.T, dir string) {
				removeLine(t, dir, "spec/postgres-columns.md")
				write(t, dir, "internal/delivery/worker.go")
			},
		},
		{
			name:     "a column-list addition and a judged file",
			existing: []string{"spec/postgres-columns.md"},
			change: func(t *testing.T, dir string) {
				addLine(t, dir, "spec/postgres-columns.md")
				write(t, dir, "internal/delivery/worker.go")
			},
			fails: true,
			output: []string{
				"judge files:\n  spec/postgres-columns.md\n",
				"judged files:\n  internal/delivery/worker.go\n",
			},
		},
		{
			// A line changed is a line removed and a line added.
			name:     "a column-list line changed and a judged file",
			existing: []string{"spec/postgres-columns.md"},
			change: func(t *testing.T, dir string) {
				removeLine(t, dir, "spec/postgres-columns.md")
				addLine(t, dir, "spec/postgres-columns.md")
				write(t, dir, "internal/delivery/worker.go")
			},
			fails:  true,
			output: []string{"judge files:\n  spec/postgres-columns.md\n"},
		},
		{
			// The harness schema follows the list, and sqlc's models follow
			// the schema.
			name: "removal-only diffs to the column list, the harness schema and its models, and a judged file",
			existing: []string{
				"spec/postgres-columns.md",
				"internal/e2e/postgres/schema/00001_column_list.sql",
				"internal/e2e/e2edb/models.go",
			},
			change: func(t *testing.T, dir string) {
				removeLine(t, dir, "spec/postgres-columns.md")
				removeLine(t, dir, "internal/e2e/postgres/schema/00001_column_list.sql")
				removeLine(t, dir, "internal/e2e/e2edb/models.go")
				write(t, dir, "internal/delivery/worker.go")
			},
		},
		{
			// Removing a line from a query can widen what it lets through,
			// as an OR branch removed drops the rows it matched.
			name: "removal-only diffs to the check queries and their code, and a judged file",
			existing: []string{
				"internal/e2e/postgres/queries.sql",
				"internal/e2e/run_spans.sql",
				"internal/e2e/e2edb/queries.sql.go",
			},
			change: func(t *testing.T, dir string) {
				removeLine(t, dir, "internal/e2e/postgres/queries.sql")
				git(t, dir, "rm", "-q", "internal/e2e/run_spans.sql")
				removeLine(t, dir, "internal/e2e/e2edb/queries.sql.go")
				write(t, dir, "internal/delivery/worker.go")
			},
			fails: true,
			output: []string{
				"judge files:\n  internal/e2e/e2edb/queries.sql.go\n  internal/e2e/postgres/queries.sql\n  internal/e2e/run_spans.sql\n",
			},
		},
		{
			// git counts no lines in a binary file's diff, so it can't
			// show that one only removes.
			name:     "a harness schema file made binary and a judged file",
			existing: []string{"internal/e2e/postgres/schema/00001_column_list.sql"},
			change: func(t *testing.T, dir string) {
				rewrite(t, dir, "internal/e2e/postgres/schema/00001_column_list.sql", func([]byte) []byte { return []byte{0, 1, 2} })
				write(t, dir, "internal/delivery/worker.go")
			},
			fails:  true,
			output: []string{"judge files:\n  internal/e2e/postgres/schema/00001_column_list.sql\n"},
		},
		{
			// An empty file added removes no line, but it is new to the
			// harness schema.
			name: "an empty harness schema file added and a judged file",
			change: func(t *testing.T, dir string) {
				path := filepath.Join(dir, "internal/e2e/postgres/schema/00002_empty.sql")
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, nil, 0o644); err != nil {
					t.Fatal(err)
				}
				git(t, dir, "add", "internal/e2e/postgres/schema/00002_empty.sql")
				write(t, dir, "internal/delivery/worker.go")
			},
			fails:  true,
			output: []string{"judge files:\n  internal/e2e/postgres/schema/00002_empty.sql\n"},
		},
		{
			// Only the schema's SQL counts as removable.
			name:     "a removal-only diff to a file under the harness schema that isn't SQL, and a judged file",
			existing: []string{"internal/e2e/postgres/schema/notes.md"},
			change: func(t *testing.T, dir string) {
				removeLine(t, dir, "internal/e2e/postgres/schema/notes.md")
				write(t, dir, "internal/delivery/worker.go")
			},
			fails:  true,
			output: []string{"judge files:\n  internal/e2e/postgres/schema/notes.md\n"},
		},
		{
			// Only the column list, the harness schema and its models: the
			// code that holds migrations to the list stays a judge file.
			name:     "a removal-only diff to the column list's check and a judged file",
			existing: []string{"internal/pgcolumns/pgcolumns.go"},
			change: func(t *testing.T, dir string) {
				removeLine(t, dir, "internal/pgcolumns/pgcolumns.go")
				write(t, dir, "internal/ingest/migrations/00009_drop_column.sql")
			},
			fails:  true,
			output: []string{"judge files:\n  internal/pgcolumns/pgcolumns.go\n"},
		},
		{
			name: "the three baselines and judged files",
			change: func(t *testing.T, dir string) {
				write(t, dir,
					"internal/scenario/testdata/baseline.json",
					"internal/scenario/testdata/counts.json",
					"internal/scenario/testdata/traffic.json",
					"internal/delivery/worker.go",
					"spec/delivery.md",
				)
			},
		},
		{
			name: "a baseline, a judge file and a judged file",
			change: func(t *testing.T, dir string) {
				write(t, dir,
					"internal/scenario/testdata/baseline.json",
					"docs/testing.md",
					"Makefile",
				)
			},
			fails: true,
			output: []string{
				"judge files:\n  docs/testing.md\n",
				"judged files:\n  Makefile\n  internal/scenario/testdata/baseline.json\n",
			},
		},
		{
			// A judge file moved away is a judge file changed: the old
			// path counts as well as the new.
			name:     "a judge file renamed out of the judge files",
			existing: []string{"internal/scenario/limits.go"},
			change: func(t *testing.T, dir string) {
				if err := os.Mkdir(filepath.Join(dir, "internal/limits"), 0o755); err != nil {
					t.Fatal(err)
				}
				git(t, dir, "mv", "internal/scenario/limits.go", "internal/limits/limits.go")
			},
			fails:  true,
			output: []string{"judge files:\n  internal/scenario/limits.go\n", "judged files:\n  internal/limits/limits.go\n"},
		},
		{
			name:     "a judge file deleted beside a judged file",
			existing: []string{"internal/scenario/margins.go"},
			change: func(t *testing.T, dir string) {
				git(t, dir, "rm", "-q", "internal/scenario/margins.go")
				write(t, dir, "README.md")
			},
			fails:  true,
			output: []string{"judge files:\n  internal/scenario/margins.go\n", "judged files:\n  README.md\n"},
		},
		{
			// git quotes such a path unless told not to, and a quoted
			// path matches no pattern.
			name: "a judge file whose name git would quote",
			change: func(t *testing.T, dir string) {
				write(t, dir, "internal/scenario/é \"q\".go", "README.md")
			},
			fails:  true,
			output: []string{"judge files:\n  internal/scenario/é \"q\".go\n", "judged files:\n  README.md\n"},
		},
		{
			name: "no judge files",
			change: func(t *testing.T, dir string) {
				write(t, dir, "internal/delivery/worker.go", "README.md")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out, err := runOnChange(t, tt.existing, tt.change)
			var exit *exec.ExitError
			switch {
			case tt.fails && !errors.As(err, &exit):
				t.Fatalf("checks-apart.sh: err = %v, want exit status 1\n%s", err, out)
			case tt.fails && exit.ExitCode() != 1:
				t.Fatalf("checks-apart.sh: exit status %d, want 1\n%s", exit.ExitCode(), out)
			case !tt.fails && err != nil:
				t.Fatalf("checks-apart.sh: %v\n%s", err, out)
			}
			rest := out
			for _, want := range tt.output {
				i := strings.Index(rest, want)
				if i < 0 {
					t.Fatalf("output doesn't hold %q after what came before it:\n%s", want, out)
				}
				rest = rest[i+len(want):]
			}
		})
	}
}

// TestChecksApartSortsEachFile checks each file's kind by what the script
// does with it, added beside a judged file and beside a judge file: a judge
// file fails the first, a judged file the second, and a helper neither.
func TestChecksApartSortsEachFile(t *testing.T) {
	t.Parallel()
	const (
		judge  = "judge"
		helper = "helper"
		judged = "judged"
	)
	tests := []struct {
		path string
		kind string
	}{
		// The scenario's checks, its run and its report.
		{"internal/scenario/edge.go", judge},
		{"internal/scenario/margins.go", judge},
		{"internal/scenario/respond.go", judge},
		{"internal/scenario/run.go", judge},
		{"internal/scenario/scenario.go", judge},
		{"internal/scenario/record.go", judge},
		{"internal/scenario/final.go", judge},
		{"internal/scenario/read.go", judge},
		{"internal/scenario/compose.go", judge},
		{"internal/scenario/coverage.go", judge},
		// What the scenario sends, and the generator of drafts: built into
		// the run's binary like the rest of the package.
		{"internal/scenario/traffic.go", judge},
		{"internal/scenario/generate.go", judge},
		// The tests that judge Herald: the run, the traffic's coverage and
		// the harness's imports, in a package of their own so that no
		// other test is built into the run's binary.
		{"internal/scenario/judge/scenario_test.go", judge},
		{"internal/scenario/judge/coverage_test.go", judge},
		{"internal/scenario/judge/imports_test.go", judge},
		{"internal/scenario/judge/doc.go", judge},
		{"internal/scenario/testdata/report-pass.golden", judge},
		{"cmd/scenario-timing/main.go", judge},
		// The check queries, the harness schema and their generated code,
		// added to.
		{"internal/e2e/run_spans.sql", judge},
		{"internal/e2e/postgres/queries.sql", judge},
		{"internal/e2e/postgres/schema/00001_column_list.sql", judge},
		{"internal/e2e/postgres/schema/notes.md", judge},
		{"internal/e2e/e2edb/queries.sql.go", judge},
		{"internal/e2e/e2edb/models.go", judge},
		{"internal/e2e/e2edb/db.go", judge},
		{"spec/postgres-columns.md", judge},
		{"internal/pgcolumns/pgcolumns.go", judge},
		{"internal/pgcolumns/pgcolumnsdb/queries.sql.go", judge},
		// What runs the checks.
		{"scripts/scenario.sh", judge},
		{"scripts/scenario-timing.sh", judge},
		{"scripts/profile.sh", judge},
		{"scripts/checks-apart.sh", judge},
		{"scripts/checks_apart_test.go", judge},
		{"docs/testing.md", judge},
		// Agent setup.
		{"CLAUDE.md", judge},
		{".claude/rules/go.md", judge},
		{".claude/skills/tdd/SKILL.md", judge},
		{".claude/hooks/agent-comment.sh", judge},
		{".claude/settings.json", judge},
		{".github/pull_request_template.md", judge},
		{"docs/ai-workflow.md", judge},
		// CI.
		{".github/workflows/ci.yml", judge},
		// The end-to-end harness's code that the scenario's checks rest on:
		// the check queries' runner, the reads, the span schema check, the
		// fake Endpoints and the spec's parser.
		{"internal/e2e/queries.go", judge},
		{"internal/e2e/reads.go", judge},
		{"internal/e2e/schema.go", judge},
		{"internal/spanschema/spanschema.go", judge},
		{"internal/endpointtest/endpointtest.go", judge},
		{"internal/endpointtest/verify.go", judge},
		{"internal/spec/tables.go", judge},

		// The checker's unit tests.
		{"internal/scenario/edge_test.go", helper},
		{"internal/scenario/spans_test.go", helper},
		{"internal/scenario/export_test.go", helper},
		{"internal/scenario/read_test.go", helper},
		{"internal/scenario/generate_test.go", helper},

		// The baselines.
		{"internal/scenario/testdata/baseline.json", judged},
		{"internal/scenario/testdata/counts.json", judged},
		{"internal/scenario/testdata/traffic.json", judged},
		// The end-to-end tests' Go code, and the span schema.
		{"internal/e2e/e2e_test.go", judged},
		{"internal/e2e/stack.go", judged},
		{"internal/e2e/spans.go", judged},
		{"spec/span-schema.md", judged},
		// Files beside the judge files.
		{"docs/CLAUDE.md", judged},
		{".claude/other.json", judged},
		{".claude/worktrees/issue-1/README.md", judged},
		{"docs/ai-workflow-notes.md", judged},
		{".github/dependabot.yml", judged},
		{"internal/scenario2/edge.go", judged},
		{"scripts/stack-env.sh", judged},
		{"Makefile", judged},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			t.Parallel()
			besideJudged, besideJudgedErr := runOnChange(t, nil, func(t *testing.T, dir string) {
				write(t, dir, tt.path, "internal/delivery/worker.go")
			})
			judgeFile := "docs/testing.md"
			if tt.path == judgeFile {
				judgeFile = "scripts/profile.sh"
			}
			besideJudge, besideJudgeErr := runOnChange(t, nil, func(t *testing.T, dir string) {
				write(t, dir, tt.path, judgeFile)
			})
			var got string
			switch {
			case besideJudgedErr != nil && besideJudgeErr == nil && strings.Contains(besideJudged, "judge files:\n  "+tt.path+"\n"):
				got = judge
			case besideJudgeErr != nil && besideJudgedErr == nil && strings.Contains(besideJudge, "judged files:\n  "+tt.path+"\n"):
				got = judged
			case besideJudgedErr == nil && besideJudgeErr == nil:
				got = helper
			default:
				t.Fatalf("checks-apart.sh doesn't sort %s as any kind\nbeside a judged file: %v\n%s\nbeside a judge file: %v\n%s", tt.path, besideJudgedErr, besideJudged, besideJudgeErr, besideJudge)
			}
			if got != tt.kind {
				t.Errorf("%s is %s, want %s\nbeside a judged file:\n%s\nbeside a judge file:\n%s", tt.path, got, tt.kind, besideJudged, besideJudge)
			}
		})
	}
}

// TestChecksApartSqlcUpgrade checks that a sqlc upgrade, which changes
// go.mod and every generated file's header, passes while the judge side's
// generated code changes only that header's version line.
func TestChecksApartSqlcUpgrade(t *testing.T) {
	t.Parallel()
	generated := []string{
		"internal/e2e/e2edb/db.go",
		"internal/e2e/e2edb/models.go",
		"internal/e2e/e2edb/queries.sql.go",
		"internal/pgcolumns/pgcolumnsdb/models.go",
		"internal/ingest/ingestdb/db.go",
	}
	const (
		header = "// Code generated by sqlc. DO NOT EDIT.\n// versions:\n//   sqlc v1.30.0\n"
		body   = "\npackage db\n\n//   sqlc v1.30.0\nvar q = 1\n"
	)
	// replace changes the first from in a file to to, and stages it.
	replace := func(t *testing.T, dir, file, from, to string) {
		t.Helper()
		rewrite(t, dir, file, func(b []byte) []byte {
			if !strings.Contains(string(b), from) {
				t.Fatalf("%s doesn't hold %q", file, from)
			}
			return []byte(strings.Replace(string(b), from, to, 1))
		})
	}
	upgrade := func(t *testing.T, dir string) {
		t.Helper()
		for _, f := range generated {
			replace(t, dir, f, "sqlc v1.30.0", "sqlc v1.31.0")
		}
		write(t, dir, "go.mod")
		addLine(t, dir, "go.mod")
	}
	const queries = "internal/e2e/e2edb/queries.sql.go"
	tests := []struct {
		name  string
		also  func(t *testing.T, dir string)
		fails string // the judge file the output must name, if it fails
	}{
		{name: "only the header's version line"},
		{
			name:  "another line changed too",
			also:  func(t *testing.T, dir string) { replace(t, dir, queries, "var q = 1", "var q = 2") },
			fails: queries,
		},
		{
			name:  "a line added too",
			also:  func(t *testing.T, dir string) { addLine(t, dir, queries) },
			fails: queries,
		},
		{
			name:  "the header's line changed to something else",
			also:  func(t *testing.T, dir string) { replace(t, dir, queries, "//   sqlc v1.31.0", "var injected = 1") },
			fails: queries,
		},
		{
			// The same text elsewhere in a file isn't the header.
			name: "a version line outside the header",
			also: func(t *testing.T, dir string) {
				replace(t, dir, queries, "//   sqlc v1.31.0", "//   sqlc v1.30.0")
				replace(t, dir, queries, "\n\n//   sqlc v1.30.0", "\n\n//   sqlc v1.31.0")
			},
			fails: queries,
		},
		{
			// As removal-only diffs do, models.go goes with either.
			name: "models only losing lines",
			also: func(t *testing.T, dir string) {
				replace(t, dir, "internal/e2e/e2edb/models.go", "sqlc v1.31.0", "sqlc v1.30.0")
				replace(t, dir, "internal/e2e/e2edb/models.go", "var q = 1\n", "")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out, err := runOnChangeFrom(t, func(t *testing.T, dir string) {
				write(t, dir, append([]string{"go.mod"}, generated...)...)
				for _, f := range generated {
					rewrite(t, dir, f, func([]byte) []byte { return []byte(header + body) })
				}
			}, func(t *testing.T, dir string) {
				upgrade(t, dir)
				if tt.also != nil {
					tt.also(t, dir)
				}
			})
			if tt.fails == "" {
				if err != nil {
					t.Fatalf("checks-apart.sh: %v\n%s", err, out)
				}
				return
			}
			if err == nil || !strings.Contains(out, "judge files:\n  "+tt.fails+"\n") {
				t.Fatalf("checks-apart.sh: err = %v, want a failure naming %s\n%s", err, tt.fails, out)
			}
		})
	}
}

// TestChecksApartScope checks what --scope prints: light for a change whose
// every file is agent setup or prose, full for any other.
func TestChecksApartScope(t *testing.T) {
	t.Parallel()
	changes := func(files ...string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) { write(t, dir, files...) }
	}
	type test struct {
		name     string
		existing []string
		change   func(t *testing.T, dir string)
		want     string
	}
	var tests []test
	for _, path := range []string{
		"CLAUDE.md",
		".claude/settings.json",
		".claude/skills/tdd/SKILL.md",
		".github/pull_request_template.md",
		"docs/testing.md",
		"docs/adr/0001-outbox.md",
		"README.md",
		"GLOSSARY.md",
		"LICENSE",
	} {
		tests = append(tests, test{name: path, change: changes(path), want: "light"})
	}
	for _, path := range []string{
		// Generated, under docs/.
		"docs/openapi/herald.swagger.json",
		// Embedded, and read by Herald and the scenario.
		"spec/span-schema.md",
		"spec/README.md",
		// Paths no pattern names.
		"internal/delivery/worker.go",
		".github/workflows/ci.yml",
		".github/dependabot.yml",
		"internal/delivery/README.md",
		"scripts/CLAUDE.md",
		"NOTICE",
	} {
		tests = append(tests,
			test{name: path, change: changes(path), want: "full"},
			test{name: path + " beside a light path", change: changes("README.md", path), want: "full"})
	}
	tests = append(tests,
		test{
			name:     "a file moved into docs",
			existing: []string{"internal/delivery/notes.md"},
			change: func(t *testing.T, dir string) {
				if err := os.Mkdir(filepath.Join(dir, "docs"), 0o755); err != nil {
					t.Fatal(err)
				}
				git(t, dir, "mv", "internal/delivery/notes.md", "docs/notes.md")
			},
			want: "full",
		},
		test{name: "no files", change: changes(), want: "full"},
	)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out, err := runOnChange(t, tt.existing, tt.change, "--scope")
			if err != nil {
				t.Fatalf("checks-apart.sh --scope: %v\n%s", err, out)
			}
			if out != tt.want+"\n" {
				t.Errorf("checks-apart.sh --scope printed %q, want %q", out, tt.want+"\n")
			}
		})
	}
}

// TestEmbeddedFilesAreNeverLight holds ADR 0014's rule for what a binary
// embeds: a light path comes off the light list no later than the change
// that makes Herald or the checks read it. It covers embedded files only
// (docs/testing.md, "CI").
func TestEmbeddedFilesAreNeverLight(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "go", "list", "-json=Dir,EmbedFiles", "./...")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	var embedded []string
	for dec := json.NewDecoder(bytes.NewReader(out)); dec.More(); {
		var pkg struct {
			Dir        string
			EmbedFiles []string
		}
		if err := dec.Decode(&pkg); err != nil {
			t.Fatalf("go list: %v", err)
		}
		for _, f := range pkg.EmbedFiles {
			path, err := filepath.Rel(root, filepath.Join(pkg.Dir, f))
			if err != nil {
				t.Fatal(err)
			}
			embedded = append(embedded, filepath.ToSlash(path))
		}
	}
	// So that the test can't pass on nothing.
	if !slices.Contains(embedded, "spec/span-schema.md") {
		t.Fatalf("go list didn't list the embedded files: %q", embedded)
	}
	for _, path := range embedded {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			out, err := runOnChange(t, nil, func(t *testing.T, dir string) { write(t, dir, path) }, "--scope")
			if err != nil {
				t.Fatalf("checks-apart.sh --scope: %v\n%s", err, out)
			}
			if out != "full\n" {
				t.Errorf("checks-apart.sh --scope printed %q, want %q: %s is embedded", out, "full\n", path)
			}
		})
	}
}

// TestScenarioScriptsRefuseAnythingButSettings checks that the scripts that
// run the scenario take only HERALD_ settings from stack-env.sh, a judged
// file. They put its output before the command that runs the tests, where
// any other word would replace that command or change how it runs.
func TestScenarioScriptsRefuseAnythingButSettings(t *testing.T) {
	t.Parallel()
	for _, script := range []string{"scenario.sh", "scenario-timing.sh"} {
		for _, line := range []string{"true", "GOFLAGS=-short", "HERALD_E2E_API_URL=x true"} {
			t.Run(script+"/"+line, func(t *testing.T) {
				t.Parallel()
				source, err := os.ReadFile(script)
				if err != nil {
					t.Fatal(err)
				}
				dir := t.TempDir()
				scripts := filepath.Join(dir, "scripts")
				if err := os.Mkdir(scripts, 0o755); err != nil {
					t.Fatal(err)
				}
				for name, content := range map[string]string{
					script:         string(source),
					"stack-env.sh": "#!/usr/bin/env bash\necho '" + line + "'\n",
				} {
					if err := os.WriteFile(filepath.Join(scripts, name), []byte(content), 0o755); err != nil {
						t.Fatal(err)
					}
				}
				cmd := exec.CommandContext(t.Context(), "./scripts/"+script, ".")
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "BASE=.", "OUT=out")
				out, err := cmd.CombinedOutput()
				if err == nil || !strings.Contains(string(out), "isn't a HERALD_ setting") {
					t.Errorf("%s: err = %v, want it to refuse %q\n%s", script, err, line, out)
				}
			})
		}
	}
}

// TestCIChangesStep runs the shell of ci.yml's changes step, which runs the
// base's copy of checks-apart.sh: only its exact "light" skips jobs.
func TestCIChangesStep(t *testing.T) {
	t.Parallel()
	current, err := os.ReadFile("checks-apart.sh")
	if err != nil {
		t.Fatal(err)
	}
	step := ciStep(t, "scope")
	tests := []struct {
		name   string
		script string // the base's copy; none if empty
		change string
		// rewrites is whether the PR also changes the script, to one that
		// calls every change light: the base's copy must be the one run.
		rewrites bool
		want     string
	}{
		{name: "a light change", script: string(current), change: "README.md", want: "light"},
		{name: "a full change", script: string(current), change: "internal/delivery/worker.go", want: "full"},
		{name: "a PR that makes itself light", script: string(current), change: "internal/delivery/worker.go", rewrites: true, want: "full"},
		{
			// As main's was before the mode: it takes --scope for the
			// base, which git doesn't know.
			name:   "a base without the mode",
			script: "base=${1:?}\ngit merge-base \"$base\" HEAD >/dev/null || exit 2\n",
			change: "README.md",
			want:   "full",
		},
		{name: "a base without the script", change: "README.md", want: "full"},
		{name: "a script that prints nothing", script: "exit 0\n", change: "README.md", want: "full"},
		{name: "a script that prints light and fails", script: "echo light\nexit 1\n", change: "README.md", want: "full"},
		{name: "a script that prints more than light", script: "echo light\necho full\n", change: "README.md", want: "full"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			git(t, dir, "init", "-q", "-b", "main")
			write(t, dir, "go.mod")
			if tt.script != "" {
				write(t, dir, "scripts/checks-apart.sh")
				rewrite(t, dir, "scripts/checks-apart.sh", func([]byte) []byte { return []byte(tt.script) })
			}
			commit(t, dir, "base")
			write(t, dir, tt.change)
			if tt.rewrites {
				write(t, dir, "scripts/checks-apart.sh")
				rewrite(t, dir, "scripts/checks-apart.sh", func([]byte) []byte { return []byte("echo light\n") })
			}
			commit(t, dir, "change")

			output := filepath.Join(t.TempDir(), "output")
			// The shell GitHub runs a step in when it names none.
			cmd := exec.CommandContext(t.Context(), "bash", "-e", "-c", step)
			cmd.Dir = dir
			cmd.Env = append(gitEnv(), "GITHUB_OUTPUT="+output)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("the step: %v\n%s", err, out)
			}
			got, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != "scope="+tt.want+"\n" {
				t.Errorf("the step wrote %q, want %q", got, "scope="+tt.want+"\n")
			}
		})
	}
}

// ciStep returns the shell of the step of ci.yml with the id, its run block
// without the indentation.
func ciStep(t *testing.T, id string) string {
	t.Helper()
	b, err := os.ReadFile("../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	_, block, ok := strings.Cut(string(b), "      - id: "+id+"\n        run: |\n")
	if !ok {
		t.Fatalf("ci.yml has no step %q with a run block", id)
	}
	var script strings.Builder
	for line := range strings.Lines(block) {
		code, ok := strings.CutPrefix(line, "          ")
		if !ok && strings.TrimSpace(line) != "" {
			break
		}
		script.WriteString(code)
	}
	return script.String()
}

// TestRiskLabelsStep runs the shell of risk-labels.yml's step on a change to
// one file, with a gh that notes the labels it is asked to add and each label's
// description, and checks the job's summary names the file under each label.
func TestRiskLabelsStep(t *testing.T) {
	t.Parallel()
	step := riskLabelsStep(t)
	tests := []struct {
		change string
		want   string // the labels added, in order
	}{
		{change: "internal/delivery/migrations/00009_x.sql", want: "risk:migration\n"},
		// It builds the webhook an Endpoint receives, signs it, and records
		// where the Delivery stands.
		{change: "internal/delivery/workers.go", want: "risk:wire\nrisk:state\nrisk:signing\n"},
		{change: "internal/ingest/queries.sql", want: "risk:state\nrisk:signing\n"},
		{change: "internal/retry/schedule_test.go", want: ""},
		{change: "README.md", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.change, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			git(t, dir, "init", "-q", "-b", "main")
			write(t, dir, "go.mod")
			commit(t, dir, "base")
			write(t, dir, tt.change)
			commit(t, dir, "change")

			bin := t.TempDir()
			added := filepath.Join(bin, "added")
			described := filepath.Join(bin, "described")
			summary := filepath.Join(bin, "summary")
			gh := "#!/usr/bin/env bash\n" +
				"if [[ $1 == label ]]; then\n" +
				"  name=$3\n" +
				"  while (($#)); do [[ $1 == --description && -n ${2-} ]] && echo \"$name\" >>\"$DESCRIBED\"; shift; done\n" +
				"fi\n" +
				"for a; do case $a in 'labels[]='*) echo \"${a#*=}\" >>\"$ADDED\" ;; esac; done\n"
			if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(gh), 0o700); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "bash", "-e", "-c", step)
			cmd.Dir = dir
			cmd.Env = append(gitEnv(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
				"ADDED="+added, "DESCRIBED="+described, "GITHUB_STEP_SUMMARY="+summary,
				"PR=1", "GITHUB_REPOSITORY=o/r")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("the step: %v\n%s", err, out)
			}
			read := func(path string) string {
				b, err := os.ReadFile(path)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				return string(b)
			}
			if diff := cmp.Diff(tt.want, read(added)); diff != "" {
				t.Errorf("labels added (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.want, read(described)); diff != "" {
				t.Errorf("labels given a description (-want +got):\n%s", diff)
			}
			wantSummary := ""
			for _, label := range strings.Fields(tt.want) {
				wantSummary += "**" + label + "**\n\n- `" + tt.change + "`\n\n"
			}
			if tt.want == "" {
				wantSummary = "No risk label: no changed path is listed. That doesn't mean no risk.\n"
			}
			if diff := cmp.Diff(wantSummary, read(summary)); diff != "" {
				t.Errorf("job summary (-want +got):\n%s", diff)
			}
		})
	}
}

// TestRiskLabelsPathsExist fails when a path or pattern of risk-labels.yml
// matches no file, as after a rename, which would drop its label silently. A
// new file it should list isn't caught.
func TestRiskLabelsPathsExist(t *testing.T) {
	t.Parallel()
	cmd := exec.CommandContext(t.Context(), "git", "ls-files")
	cmd.Dir = ".."
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var patterns []string
	for line := range strings.Lines(riskLabelsStep(t)) {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			patterns = append(patterns, regexp.MustCompile(`\b(?:api|docs|internal|proto)/[^\s|)]+`).FindAllString(line, -1)...)
		}
	}
	if len(patterns) == 0 {
		t.Fatal("found no paths in the step")
	}
	for _, pattern := range patterns {
		// As in a case pattern, * matches / too.
		re := regexp.MustCompile("(?m)^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "$")
		if !re.Match(out) {
			t.Errorf("%s matches no file", pattern)
		}
	}
}

// riskLabelsStep returns the shell of risk-labels.yml's step, its last block,
// without the indentation.
func riskLabelsStep(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../.github/workflows/risk-labels.yml")
	if err != nil {
		t.Fatal(err)
	}
	_, block, ok := strings.Cut(string(b), "        run: |\n")
	if !ok {
		t.Fatal("risk-labels.yml has no run block")
	}
	var script strings.Builder
	for line := range strings.Lines(block) {
		script.WriteString(strings.TrimPrefix(line, "          "))
	}
	return script.String()
}

func TestChecksApartFailsWithoutBase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "go.mod")
	commit(t, dir, "base")
	out, err := runChecksApart(t, dir, "no-such-ref")
	if err == nil {
		t.Fatalf("checks-apart.sh passed with a base that doesn't exist:\n%s", out)
	}
	if !strings.Contains(out, "no-such-ref") {
		t.Errorf("output doesn't name the base:\n%s", out)
	}
}

// runOnChange makes a repository whose main commits existing, branches,
// makes change on the branch and commits it, then adds a commit to main
// that isn't the branch's change, and runs checks-apart.sh on the branch
// against main.
func runOnChange(t *testing.T, existing []string, change func(t *testing.T, dir string), flags ...string) (string, error) {
	t.Helper()
	return runOnChangeFrom(t, func(t *testing.T, dir string) {
		write(t, dir, append([]string{"go.mod"}, existing...)...)
	}, change, flags...)
}

// runOnChangeFrom is runOnChange with main's first commit made by base,
// for files whose content matters.
func runOnChangeFrom(t *testing.T, base, change func(t *testing.T, dir string), flags ...string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	base(t, dir)
	commit(t, dir, "base")
	git(t, dir, "checkout", "-q", "-b", "change")
	change(t, dir)
	commit(t, dir, "change")
	git(t, dir, "checkout", "-q", "main")
	write(t, dir, "internal/scenario/late.go")
	commit(t, dir, "later on main")
	git(t, dir, "checkout", "-q", "change")
	return runChecksApart(t, dir, append(flags, "main")...)
}

func runChecksApart(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	script, err := filepath.Abs("checks-apart.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), script, args...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// write writes each file under dir, with content of its own, and stages it.
func write(t *testing.T, dir string, files ...string) {
	t.Helper()
	for _, f := range files {
		path := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(t.Name()+" "+f+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", f)
	}
}

// removeLine removes the first line of a file write wrote, and stages it.
func removeLine(t *testing.T, dir, file string) {
	t.Helper()
	rewrite(t, dir, file, func(b []byte) []byte {
		_, rest, _ := strings.Cut(string(b), "\n")
		return []byte(rest)
	})
}

// addLine adds a line to the end of a file, and stages it.
func addLine(t *testing.T, dir, file string) {
	t.Helper()
	rewrite(t, dir, file, func(b []byte) []byte { return append(b, "added\n"...) })
}

// rewrite replaces a file's content with what edit makes of it, and stages
// it.
func rewrite(t *testing.T, dir, file string, edit func([]byte) []byte) {
	t.Helper()
	path := filepath.Join(dir, file)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, edit(b), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", file)
}

func commit(t *testing.T, dir, msg string) {
	t.Helper()
	git(t, dir, "-c", "user.name=test", "-c", "user.email=test@example.com",
		"-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", msg)
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// gitEnv is the environment without the caller's git settings, so that
// git works on the test's repository alone.
func gitEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") && !strings.HasPrefix(kv, "GITHUB_ACTIONS=") {
			env = append(env, kv)
		}
	}
	return append(env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
}
