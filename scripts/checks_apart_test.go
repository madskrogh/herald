package scripts

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
			// Only the schema's SQL: a line removed from the Go that embeds
			// it, such as its go:embed directive, can empty the schema.
			name:     "a removal-only diff to the harness schema's Go and a judged file",
			existing: []string{"internal/e2e/postgres/schema/embed.go"},
			change: func(t *testing.T, dir string) {
				removeLine(t, dir, "internal/e2e/postgres/schema/embed.go")
				write(t, dir, "internal/delivery/worker.go")
			},
			fails:  true,
			output: []string{"judge files:\n  internal/e2e/postgres/schema/embed.go\n"},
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
		{"internal/e2e/postgres/schema/embed.go", judge},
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
func runOnChange(t *testing.T, existing []string, change func(t *testing.T, dir string)) (string, error) {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	write(t, dir, append([]string{"go.mod"}, existing...)...)
	commit(t, dir, "base")
	git(t, dir, "checkout", "-q", "-b", "change")
	change(t, dir)
	commit(t, dir, "change")
	git(t, dir, "checkout", "-q", "main")
	write(t, dir, "internal/scenario/late.go")
	commit(t, dir, "later on main")
	git(t, dir, "checkout", "-q", "change")
	return runChecksApart(t, dir, "main")
}

func runChecksApart(t *testing.T, dir, base string) (string, error) {
	t.Helper()
	script, err := filepath.Abs("checks-apart.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), script, base)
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
