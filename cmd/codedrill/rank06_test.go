package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luvcie/codedrill/internal/drill"
	"github.com/luvcie/codedrill/internal/mode"
	"github.com/luvcie/codedrill/internal/referenceview"
	"github.com/luvcie/codedrill/internal/runner"
)

func TestRank6CategoryCLIAndEmbeddedViewer(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, args := range [][]string{{"list", "42/rank 6"}, {"list", "rank 6"}, {"search", "rank 6"}} {
		code, out, errOut := runCLI(t, args...)
		if code != 0 || !strings.Contains(out, "42/rank 6") || !strings.Contains(out, "rank06-mini_serv") || strings.Contains(out, "rank05-vect2") {
			t.Fatalf("%v unexpected output: code=%d out=%s err=%s", args, code, out, errOut)
		}
	}
	code, out, errOut := runCLI(t, "info", "rank06-mini_serv")
	if code != 0 || !strings.Contains(out, "Assignment name  : mini_serv") || !strings.Contains(out, "Entry file:    mini_serv.c") {
		t.Fatalf("info rank06-mini_serv failed: code=%d out=%s err=%s", code, out, errOut)
	}
	code, out, errOut = runCLI(t, "solution", "rank06-mini_serv")
	if code != 0 || !strings.Contains(out, "Source: built-in") || !strings.Contains(out, "mini_serv.c") {
		t.Fatalf("solution rank06-mini_serv unexpected: code=%d out=%s err=%s", code, out, errOut)
	}

	drills, err := drill.LoadDrills()
	if err != nil {
		t.Fatal(err)
	}
	d := drill.Find(drills, "rank06-mini_serv")
	if d == nil {
		t.Fatal("rank06-mini_serv missing")
	}
	for _, options := range []mode.Options{mode.Study(), mode.Copy(), mode.Exam()} {
		workspace := t.TempDir()
		snapshot := runner.ReferenceSession{
			Version: 1, Workspace: workspace, DrillID: d.ID,
			EntryFile: d.EntryFile, Language: d.Language, StudentFiles: d.StudentFiles, Options: &options,
		}
		policy := filepath.Join(t.TempDir(), "session.json")
		data, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(policy, data, 0600); err != nil {
			t.Fatal(err)
		}
		visible, err := visibleReferenceSession(policy)
		if !options.ShowReference {
			if err != errReferenceHidden {
				t.Fatalf("rank06-mini_serv exposed hidden reference: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		files, err := loadViewerFiles(visible)
		if err != nil || len(files["mini_serv.c"]) == 0 {
			t.Fatalf("rank06-mini_serv viewer has no embedded reference: %v", err)
		}
		viewer := referenceview.New(files, "", visible.Drill().InitialFile())
		if viewer.CurrentFile() != "mini_serv.c" {
			t.Fatalf("viewer opened %q, want mini_serv.c", viewer.CurrentFile())
		}
		entries, err := os.ReadDir(workspace)
		if err != nil || len(entries) != 0 {
			t.Fatalf("viewer extracted references into the workspace: %v, %v", entries, err)
		}
	}
}
