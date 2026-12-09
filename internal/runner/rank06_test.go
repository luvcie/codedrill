package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luvcie/codedrill/internal/compare"
	"github.com/luvcie/codedrill/internal/drill"
	"github.com/luvcie/codedrill/internal/mode"
	"github.com/luvcie/codedrill/internal/solutions"
)

func TestRank06MiniServWorkspaceStartResetReferenceAndTester(t *testing.T) {
	for _, command := range []string{"gcc", "python3", "bash"} {
		if _, err := exec.LookPath(command); err != nil {
			t.Skipf("rank 6 runtime checks need %s", command)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	drills, err := drill.LoadDrills()
	if err != nil {
		t.Fatal(err)
	}
	d := drill.Find(drills, "rank06-mini_serv")
	if d == nil || !d.IsPreset || d.Dir != "" || d.Category != "42/rank 6" {
		t.Fatalf("rank06-mini_serv missing: %+v", d)
	}

	// Built-in reference solution must resolve cleanly and stay out of the workspace.
	src, err := solutions.ResolveVariant(d.ID, d.Dir, solutions.HeaderOnly)
	if err != nil || src == nil || src.Local || len(src.Files) != 1 || src.Files[0].Rel != "mini_serv.c" {
		t.Fatalf("built-in reference unavailable for %s: %+v, %v", d.ID, src, err)
	}
	refData, err := src.Files[0].Read()
	if err != nil || len(refData) == 0 {
		t.Fatalf("could not read reference solution: %v", err)
	}

	starter, ok := d.StarterContent("mini_serv.c")
	if !ok || len(starter) == 0 {
		t.Fatal("missing starter content for mini_serv.c")
	}
	if string(refData) == starter {
		t.Fatal("starter code must not contain the reference solution")
	}

	for _, opts := range []mode.Options{mode.Study(), mode.Copy(), mode.Exam()} {
		s, err := NewSessionWithOptions(*d, 0, "", Options{ReferenceOptions: &opts})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Cleanup)
		policy, err := LoadReferenceSession(s.referencePolicy)
		if err != nil || *policy.Options != opts {
			t.Fatalf("mode policy changed: %+v, %v", policy, err)
		}
		assertFileContent(t, s.Workspace, "mini_serv.c", starter)
		assertFileContent(t, s.Workspace, ".starter_code", starter)
		assertFileContent(t, s.Workspace, "main.c", d.ExtraFiles["main.c"])
		assertFileContent(t, s.Workspace, "server.py", d.ExtraFiles["server.py"])
		assertFileContent(t, s.Workspace, "test_mini_serv.py", d.ExtraFiles["test_mini_serv.py"])
		if _, err := os.Stat(filepath.Join(s.Workspace, "solution")); !os.IsNotExist(err) {
			t.Fatalf("unexpected solution directory in workspace: %v", err)
		}
		// Starter workspace must never match the reference in Copy mode.
		cmpRes, err := compare.CompareVariant(*d, s.Workspace, solutions.HeaderOnly)
		if err != nil || cmpRes.Exact {
			t.Fatalf("starter workspace unexpectedly matched reference: %+v, %v", cmpRes, err)
		}
	}

	opts := mode.Exam()
	s, err := NewSessionWithOptions(*d, 0, "", Options{ReferenceOptions: &opts})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Cleanup()

	// Fresh workspace must show no diff and must not pass tests unmodified.
	out, err := exec.Command(filepath.Join(s.Workspace, "d")).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "No changes in mini_serv.c yet.") {
		t.Fatalf("fresh diff output = %q, err = %v", out, err)
	}
	if passed, output := s.RunTests(); passed || !strings.Contains(output, "Write your implementation") {
		t.Fatalf("unmodified starter passed tests: passed=%v output=%q", passed, output)
	}

	// Empty mini_serv.c must also fail.
	entry := filepath.Join(s.Workspace, "mini_serv.c")
	if err := os.WriteFile(entry, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if passed, output := s.RunTests(); passed || !strings.Contains(output, "Write your implementation") {
		t.Fatalf("empty mini_serv.c passed tests: passed=%v output=%q", passed, output)
	}

	// A trivial program that compiles as C must fail functional tests (proving t runs test_mini_serv.py).
	if err := os.WriteFile(entry, []byte("int main(void) { return 0; }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if passed, output := s.RunTests(); passed || !strings.Contains(output, "Compiler:") || !strings.Contains(output, "FAIL  cli_arguments") {
		t.Fatalf("trivial compiling program did not run/fail functional tester: passed=%v output=%q", passed, output)
	}

	// Exact reference passes all mandatory core checks (with non-blocking supplementary warnings)
	// and satisfies Study, Exam, and Copy modes.
	if err := os.WriteFile(entry, refData, 0644); err != nil {
		t.Fatal(err)
	}
	passed, output := s.RunTests()
	if !passed {
		t.Fatalf("built-in reference failed mandatory core checks:\n%s", output)
	}
	for _, want := range []string{
		"core 16/16 passed",
		"WARN  [supplementary] slow_client_backpressure",
		"WARN  [supplementary] partial_send_delivery",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("tester output missing %q:\n%s", want, output)
		}
	}
	exact, err := compare.CompareVariant(*d, s.Workspace, solutions.HeaderOnly)
	if err != nil || !exact.Exact {
		t.Fatalf("reference did not satisfy exact comparison: %+v, %v", exact, err)
	}
	for _, gate := range []mode.Options{mode.Study(), mode.Copy(), mode.Exam()} {
		if !mode.Evaluate(gate, passed, &exact, nil).Passed {
			t.Fatalf("built-in reference rejected in mode %+v", gate)
		}
	}

	// A compiling behavioral mutation must fail mandatory core checks.
	mutated := strings.Replace(string(refData), `"client %d: "`, `"client %d:"`, 1)
	if mutated == string(refData) {
		t.Fatal("behavioral mutation target not found in reference")
	}
	if err := os.WriteFile(entry, []byte(mutated), 0644); err != nil {
		t.Fatal(err)
	}
	if passed, output := s.RunTests(); passed || strings.Contains(output, "error:") {
		t.Fatalf("behavioral mutation must compile and fail at runtime: passed=%v output=%s", passed, output)
	}

	// Alternative source (non-exact) fails Copy mode even when tests pass.
	if err := os.WriteFile(entry, append(refData, []byte("\nint extra_symbol = 1;\n")...), 0644); err != nil {
		t.Fatal(err)
	}
	alt, err := compare.CompareVariant(*d, s.Workspace, solutions.HeaderOnly)
	if err != nil || alt.Exact || mode.Evaluate(mode.Copy(), true, &alt, nil).Passed {
		t.Fatalf("modified source unexpectedly passed Copy mode: %+v, %v", alt, err)
	}

	// Reset must restore the exact starter code (not empty and not the reference) and keep resources intact.
	cmd := exec.Command(filepath.Join(s.Workspace, "d"), "-r", "-y")
	out, err = cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "starter baseline") {
		t.Fatalf("reset failed: %q, err=%v", out, err)
	}
	assertFileContent(t, s.Workspace, "mini_serv.c", starter)
	assertFileContent(t, s.Workspace, "main.c", d.ExtraFiles["main.c"])
	assertFileContent(t, s.Workspace, "server.py", d.ExtraFiles["server.py"])
	assertFileContent(t, s.Workspace, "test_mini_serv.py", d.ExtraFiles["test_mini_serv.py"])

	// Invalid C code must fail compilation.
	if err := os.WriteFile(entry, []byte("this is not valid C\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if passed, output := s.RunTests(); passed || !strings.Contains(output, "error:") {
		t.Fatalf("invalid C code unexpectedly passed: passed=%v output=%q", passed, output)
	}
}
