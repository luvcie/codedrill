package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/luvcie/codedrill/internal/mode"
	"github.com/luvcie/codedrill/internal/storage"
)

func newBackToBackTestModel(t *testing.T) *MainModel {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m, err := NewMainModel()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Cleanup)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 50})
	return m
}

func openBackToBack(t *testing.T, m *MainModel) {
	t.Helper()
	m.Update(runeKey("/"))
	typeSearch(m, "back to back")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.state != StateBriefing || m.activeDrill.ID != backToBackVect2ID {
		t.Fatalf("menu did not open Vect2 briefing: state %v, drill %v", m.state, m.activeDrill)
	}
}

func startBackToBackTestRun(t *testing.T, m *MainModel) string {
	t.Helper()
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.state != StateCountdown {
		t.Fatalf("want countdown, got state %v", m.state)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.state != StateSprinting || m.session == nil || m.accumulatedTime != 0 {
		t.Fatalf("expected a fresh sprint, got state %v, time %v, session %v", m.state, m.accumulatedTime, m.session)
	}
	return m.session.Workspace
}

func evaluateBackToBackTestRun(m *MainModel, duration time.Duration) {
	m.Update(sprintFinishedMsg{})
	m.Update(evalFinishedMsg{id: m.evalID, session: m.session, passed: true})
	m.accumulatedTime = duration
	m.evalReadyTime = time.Now().Add(-time.Second)
}

func TestBackToBackMenuRowSitsBesideRank05(t *testing.T) {
	m := newBackToBackTestModel(t)
	switchToCategory(t, m, "42")
	idx, group := findSubcategory(t, m, "rank 5")
	if group.collapsed {
		m.list.Select(idx)
		m.activateSelected()
	}
	items := m.list.Items()
	for _, id := range []string{backToBackVect2ID, backToBackLifeID} {
		found := false
		for i := idx + 1; i < len(items); i++ {
			it := items[i].(drillItem)
			if it.backToBack {
				break
			}
			if it.isGroup() || it.isAdd {
				t.Fatal("Back to Back row is missing from the Rank 05 group")
			}
			found = found || it.drill.ID == id
		}
		if !found {
			t.Fatalf("Back to Back row does not follow %s", id)
		}
	}
	openBackToBack(t, m)
	if m.categoryFilter != "42" {
		t.Fatalf("search left the 42 tab for %s", m.categoryFilter)
	}
}

func TestBackToBackRecordsEachDrillAndSumsTheirTimes(t *testing.T) {
	m := newBackToBackTestModel(t)
	if err := mode.SavePreferences(backToBackVect2ID, mode.Preferences{Options: mode.Exam(), NoLint: true, ReferenceVariant: "split"}); err != nil {
		t.Fatal(err)
	}
	openBackToBack(t, m)
	for _, key := range []string{"n", "p", "r"} {
		m.Update(runeKey(key))
	}
	firstWorkspace := startBackToBackTestRun(t, m)
	if m.activeDrill.ID != backToBackVect2ID || m.runMode != mode.Exam() || !m.runNoLint || m.runReference != "split" {
		t.Fatal("Vect2 sprint did not retain its drill and preferences")
	}
	evaluateBackToBackTestRun(m, 11*time.Minute)

	path, err := storage.GetHistoryPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0755); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.state != StateEvaluating || m.saveErr == nil || len(m.history.Attempts) != 0 {
		t.Fatal("a failed save advanced the sequence or recorded a run")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.state != StateResults || !strings.Contains(ansi.Strip(m.View()), "Game of Life briefing") {
		t.Fatal("Vect2 results do not offer the next briefing after saving")
	}
	for _, key := range []string{"n", "p", "r", "b", "l", "n", "p", "s"} {
		m.Update(runeKey(key))
	}
	if m.state != StateLeaderboard || m.activeDrill.ID != backToBackVect2ID {
		t.Fatal("a result or history shortcut changed the drill")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.state != StateBriefing || m.activeDrill.ID != backToBackLifeID || m.session != nil {
		t.Fatal("continuing did not open a fresh Game of Life briefing")
	}
	if secondWorkspace := startBackToBackTestRun(t, m); firstWorkspace == secondWorkspace {
		t.Fatal("Game of Life reused the Vect2 workspace")
	}
	if m.runMode != mode.Study() || m.runNoLint || m.runReference == "split" {
		t.Fatal("Game of Life inherited Vect2 preferences")
	}
	evaluateBackToBackTestRun(m, 6*time.Minute)
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.state != StateResults {
		t.Fatal("Game of Life pass did not reach its results")
	}

	saved, err := storage.LoadHistory()
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Attempts) != 2 {
		t.Fatalf("saved %d runs, want one per drill", len(saved.Attempts))
	}
	if a := saved.Attempts[0]; a.DrillID != backToBackVect2ID || a.Mode != storage.ExamMode || !a.NoLint {
		t.Fatalf("incorrect Vect2 record: %+v", a)
	}
	if a := saved.Attempts[1]; a.DrillID != backToBackLifeID || a.Mode != storage.StudyMode || a.NoLint {
		t.Fatalf("incorrect Game of Life record: %+v", a)
	}
	if saved.GetPB(backToBackVect2ID, storage.ExamMode) != 11*time.Minute || saved.GetPB(backToBackLifeID, storage.StudyMode) != 6*time.Minute {
		t.Fatal("saved leaderboard times do not match the two runs")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.state != StateBackToBackDone {
		t.Fatalf("both drills saved but state is %v", m.state)
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"BACK TO BACK COMPLETE", "Vect2           11m 00.000s", "Game of Life    06m 00.000s", "Total           17m 00.000s"} {
		if !strings.Contains(view, want) {
			t.Fatalf("completion screen lacks %q:\n%s", want, view)
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.state != StateMenu || m.backToBack != nil {
		t.Fatal("leaving the summary kept the sequence active")
	}
}

func TestBackToBackCancelKeepsFinishedRunsOnly(t *testing.T) {
	for _, from := range []string{"result", "briefing", "editor", "evaluation"} {
		t.Run(from, func(t *testing.T) {
			m := newBackToBackTestModel(t)
			openBackToBack(t, m)
			m.Update(runeKey("2"))
			startBackToBackTestRun(t, m)
			evaluateBackToBackTestRun(m, 11*time.Minute)
			m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			if m.state != StateResults {
				t.Fatal("Vect2 did not reach its result screen")
			}
			if from != "result" {
				m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			}
			switch from {
			case "editor":
				workspace := startBackToBackTestRun(t, m)
				if err := os.WriteFile(filepath.Join(workspace, ".codedrill-back"), nil, 0600); err != nil {
					t.Fatal(err)
				}
				m.Update(sprintFinishedMsg{zellij: true})
			case "evaluation":
				startBackToBackTestRun(t, m)
				evaluateBackToBackTestRun(m, 6*time.Minute)
				m.Update(tea.KeyMsg{Type: tea.KeyEsc})
			default:
				m.Update(tea.KeyMsg{Type: tea.KeyEsc})
			}
			if m.state != StateMenu || m.backToBack != nil || m.session != nil {
				t.Fatalf("cancel returned state %v, sequence %v, session %v", m.state, m.backToBack, m.session)
			}
			if len(m.history.Attempts) != 1 || m.history.GetPB(backToBackVect2ID, storage.ExamMode) != 11*time.Minute {
				t.Fatalf("cancel changed the saved runs: %+v", m.history.Attempts)
			}
		})
	}
}
