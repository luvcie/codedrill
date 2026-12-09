package drill

import (
	"slices"
	"strings"
	"testing"
)

func TestRank06MiniServBuiltin(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	drills, err := LoadDrills()
	if err != nil {
		t.Fatal(err)
	}
	d := Find(drills, "rank06-mini_serv")
	if d == nil {
		t.Fatal("rank06-mini_serv not found")
	}
	if !d.IsPreset || d.Dir != "" {
		t.Fatalf("unexpected preset metadata: %+v", d)
	}
	if d.Title != "mini_serv" || d.Category != "42/rank 6" || d.Language != "c" || d.Difficulty != "hard" {
		t.Fatalf("unexpected drill fields: %+v", d)
	}
	if d.EntryFile != "mini_serv.c" || !slices.Equal(d.StudentFiles, []string{"mini_serv.c"}) || len(d.OptionalStudentFiles) != 0 {
		t.Fatalf("unexpected student ownership: entry=%q student=%v optional=%v", d.EntryFile, d.StudentFiles, d.OptionalStudentFiles)
	}
	if d.StarterCode != "" {
		t.Fatalf("legacy StarterCode should stay empty, got %d bytes", len(d.StarterCode))
	}
	if d.TestCommand != "gcc mini_serv.c -o mini_serv && python3 test_mini_serv.py" {
		t.Fatalf("unexpected test command: %q", d.TestCommand)
	}

	for _, want := range []string{
		"Assignment name  : mini_serv",
		"Expected files   : mini_serv.c",
		"Allowed functions: write, close, select, socket, accept, listen, send, recv, bind, strstr, malloc, realloc, free, calloc, bzero, atoi, sprintf, strlen, exit, strcpy, strcat, memset",
		"Your program must not contains #define preproc",
		"Your program must only listen to 127.0.0.1",
		"Hint: To test you can use fcntl(fd, F_SETFL, O_NONBLOCK) but use select and NEVER check EAGAIN (man 2 send)",
	} {
		if !strings.Contains(d.Description, want) {
			t.Errorf("subject missing verbatim line %q", want)
		}
	}

	starter, ok := d.StarterContent("mini_serv.c")
	if !ok || starter == "" {
		t.Fatal("mini_serv.c starter content missing")
	}
	mainResource, ok := d.ExtraFiles["main.c"]
	if !ok || mainResource != starter {
		t.Fatal("resources/main.c missing or differs from starter/mini_serv.c")
	}
	for _, want := range []string{
		"int extract_message(char **buf, char **msg)",
		"char *str_join(char *buf, char *add)",
		"servaddr.sin_addr.s_addr = htonl(2130706433); //127.0.0.1",
		"servaddr.sin_port = htons(8081);",
		"connfd = accept(sockfd, (struct sockaddr *)&cli, &len);",
		`printf("server acccept failed...\n");`,
	} {
		if !strings.Contains(starter, want) {
			t.Errorf("starter code altered; missing %q", want)
		}
	}

	serverPy, ok := d.ExtraFiles["server.py"]
	if !ok || !strings.Contains(serverPy, "port = 9990") || !strings.Contains(serverPy, "conn.recv(3001)") {
		t.Fatalf("server.py resource missing or altered: %q", serverPy)
	}
	testerPy, ok := d.ExtraFiles["test_mini_serv.py"]
	if !ok || !strings.Contains(testerPy, "test_slow_client_backpressure") {
		t.Fatalf("test_mini_serv.py resource missing: %d bytes", len(testerPy))
	}
}

func TestNormalizeCategoryRank6(t *testing.T) {
	for _, in := range []string{"42/rank 6", " 42 / rank 6 ", "42/RANK 6"} {
		if got := NormalizeCategory(in); got != "42/rank 6" {
			t.Errorf("NormalizeCategory(%q) = %q, want 42/rank 6", in, got)
		}
	}
}

func TestStarterFileMapValidation(t *testing.T) {
	valid := Drill{EntryFile: "mini_serv.c", StarterFiles: map[string]string{"./mini_serv.c": "int main(){}"}}
	got, err := valid.StarterFileMap()
	if err != nil || got["mini_serv.c"] != "int main(){}" {
		t.Fatalf("valid StarterFileMap = %v, %v", got, err)
	}
	for _, bad := range []Drill{
		{EntryFile: "mini_serv.c", StarterFiles: map[string]string{"../outside.c": "x"}},
		{EntryFile: "mini_serv.c", StarterFiles: map[string]string{"other.c": "x"}},
		{EntryFile: "mini_serv.c", StarterFiles: map[string]string{"mini_serv.c": "a", "./mini_serv.c": "b"}},
	} {
		if _, err := bad.StarterFileMap(); err == nil {
			t.Errorf("expected StarterFileMap error for %+v", bad.StarterFiles)
		}
	}
}
