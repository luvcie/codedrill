package solutions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRank06ReferenceAndOverride(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	source, err := ResolveVariant("rank06-mini_serv", "", HeaderOnly)
	if err != nil || source == nil || source.Local || source.Dir != "built-in" || len(source.Files) != 1 || source.Files[0].Rel != "mini_serv.c" {
		t.Fatalf("built-in rank 6 reference unavailable: %+v, %v", source, err)
	}
	data, err := source.Files[0].Read()
	if err != nil || !strings.Contains(string(data), "void notify_other(int author, char *str)") {
		t.Fatalf("unexpected built-in rank 6 reference content: %v", err)
	}

	dir, err := OverlayDir("rank06-mini_serv")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "mini_serv.c", "/* local override */")
	source, err = ResolveVariant("rank06-mini_serv", "", HeaderOnly)
	if err != nil || source == nil || !source.Local || len(source.Files) != 1 {
		t.Fatalf("local overlay did not win: %+v, %v", source, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	custom := t.TempDir()
	source, err = ResolveVariant("rank06-mini_serv", custom, HeaderOnly)
	if err != nil || source != nil {
		t.Fatalf("custom drill inherited built-in reference: %+v, %v", source, err)
	}
	writeFile(t, filepath.Join(custom, "solution"), "mini_serv.c", "/* custom bundled */")
	source, err = ResolveVariant("rank06-mini_serv", custom, HeaderOnly)
	if err != nil || source == nil || len(source.Files) != 1 || source.Files[0].Rel != "mini_serv.c" {
		t.Fatalf("custom bundled reference did not win: %+v, %v", source, err)
	}
}
