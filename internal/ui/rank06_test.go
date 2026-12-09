package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/luvcie/codedrill/internal/mode"
	"github.com/luvcie/codedrill/internal/storage"
)

func TestRank6RandomCategoryFilters(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, filter := range []string{"42/rank 6", "rank 6", "42/RANK 6"} {
		m, err := NewMainModelWithRandomFiltered(filter)
		if err != nil {
			t.Fatal(err)
		}
		if m.activeDrill == nil || m.activeDrill.Category != "42/rank 6" || m.activeDrill.ID != "rank06-mini_serv" {
			t.Fatalf("random filter %q chose the wrong drill: %+v", filter, m.activeDrill)
		}
	}
}

func TestRank06MenuBriefingAndRetry(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m, err := NewMainModel()
	if err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 60})
	switchToCategory(t, m, "42")
	index, group := findSubcategory(t, m, "rank 6")
	if group.count != 1 || group.collapsed {
		t.Fatalf("fresh rank 6 group: %+v", group)
	}
	if !listHasDrill(m, "rank06-mini_serv") {
		t.Fatal("expanded rank 6 group does not list rank06-mini_serv")
	}
	m.list.Select(index)
	m.activateSelected()
	if listHasDrill(m, "rank06-mini_serv") {
		t.Fatal("collapsed rank 6 group exposes its children")
	}
	m.activateSelected()
	if !listHasDrill(m, "rank06-mini_serv") {
		t.Fatal("re-expanded rank 6 group lost rank06-mini_serv")
	}

	briefing, err := NewMainModelWithTarget("rank06-mini_serv")
	if err != nil {
		t.Fatal(err)
	}
	// Study, Exam, and Copy modes are all available with the built-in reference solution.
	for _, preset := range []string{"1", "2"} {
		briefing.Update(runeKey(preset))
		if issue := briefing.briefingProblem(); issue != "" {
			t.Fatalf("rank06-mini_serv mode %s is unavailable: %s", preset, issue)
		}
	}
	briefing.Update(runeKey("1"))
	if notice := briefing.briefingReferenceNotice(); notice != "" {
		t.Fatalf("unexpected reference notice in Study mode: %q", notice)
	}
	briefing.setBriefingOptions(briefing.activeDrill, mode.Copy())
	if issue := briefing.briefingProblem(); issue != "" {
		t.Fatalf("Copy mode should be available with built-in reference, got %q", issue)
	}

	// Starting and retrying must reproduce the exact starter code, not an empty file.
	zero, sound := 0, false
	if err := storage.SaveConfig(storage.Config{Countdown: &zero, Sound: &sound}); err != nil {
		t.Fatal(err)
	}
	wantStarter, ok := briefing.activeDrill.StarterContent("mini_serv.c")
	if !ok || wantStarter == "" {
		t.Fatal("missing starter content")
	}
	briefing.setBriefingOptions(briefing.activeDrill, mode.Exam())
	briefing.runMode = mode.Exam()
	briefing.launchSprintSession()
	if briefing.session == nil {
		t.Fatal(briefing.setupErr)
	}
	t.Cleanup(briefing.Cleanup)
	first := briefing.session
	path := filepath.Join(first.Workspace, first.EntryFile)
	if data, err := os.ReadFile(path); err != nil || string(data) != wantStarter {
		t.Fatalf("initial sprint file mismatch: err=%v len=%d want=%d", err, len(data), len(wantStarter))
	}
	if err := os.WriteFile(path, []byte("student edit"), 0644); err != nil {
		t.Fatal(err)
	}
	briefing.resultDrill = *briefing.activeDrill
	briefing.endSession()
	briefing.state = StateResults
	briefing.updateResults(runeKey("r"))
	if briefing.session == nil || briefing.session.Workspace == first.Workspace {
		t.Fatalf("retry did not create a fresh workspace: %v", briefing.setupErr)
	}
	if data, err := os.ReadFile(filepath.Join(briefing.session.Workspace, "mini_serv.c")); err != nil || string(data) != wantStarter {
		t.Fatalf("retry did not restore starter code: err=%v len=%d want=%d", err, len(data), len(wantStarter))
	}

	// Completing a run when core tests pass with supplementary warnings must record timing and PB.
	briefing.state = StateEvaluating
	briefing.evalPending = false
	briefing.evalReadyTime = time.Now().Add(-time.Second)
	briefing.evalPassed = true
	briefing.evalOutput = "mini_serv: core 16/16 passed, supplementary stress 0/2 passed\nWARN  [supplementary] slow_client_backpressure\n"
	briefing.accumulatedTime = 5 * time.Minute
	briefing.updateEvaluating(tea.KeyMsg{Type: tea.KeyEnter})
	if briefing.state != StateResults {
		t.Fatalf("expected StateResults after passing run with supplementary warnings, got %v", briefing.state)
	}
	if briefing.lastDuration != 5*time.Minute || !briefing.isPB {
		t.Fatalf("timing/PB not recorded: lastDuration=%v isPB=%v", briefing.lastDuration, briefing.isPB)
	}
	hist, err := storage.LoadHistory()
	if err != nil {
		t.Fatal(err)
	}
	if pb := hist.GetPB("rank06-mini_serv", storage.ExamMode); pb != 5*time.Minute {
		t.Fatalf("saved Exam PB = %v, want %v", pb, 5*time.Minute)
	}
}
