package runner

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/luvcie/codedrill/internal/drill"
	"github.com/luvcie/codedrill/internal/mode"
	"github.com/luvcie/codedrill/internal/solutions"
	"github.com/luvcie/codedrill/internal/storage"
	"github.com/luvcie/codedrill/internal/typingsound"
)

type Session struct {
	SessionName string
	Workspace   string
	EntryFile   string
	TestCommand string
	StartTime   time.Time
	Submits     int

	drill           drill.Drill
	pb              time.Duration
	recordLabel     string
	logoRGB         string
	referenceDir    string
	referencePolicy string
	typingPack      string
	noLint          bool
}

// Options carries the sprint's reference policy. An absent policy denies source access.
type Options struct {
	ReferenceOptions *mode.Options
	ReferenceVariant solutions.Variant
	// NoLint turns off Helix language servers in the workspace.
	NoLint bool
}

const CrocArt = ":==8-;;;;;;;;,,,    ,\n" +
	"`\"\"-=,)===,)=\"''''''\n" +
	"   '''  '''"

// editorShimDir is the workspace directory the pane shells put on PATH. Its
// editor shim keeps later editor launches on the typing-sound wrapper after the
// first editor exits.
const editorShimDir = ".codedrill-editor"

const backMarker = ".codedrill-back"

// helixDir is the workspace-local Helix config. With NoLint it holds a
// languages.toml that gives each drill language an empty language-servers list.
const helixDir = ".helix"

// starterDir stores per-file starter baselines for diff/reset and untouched-work checks.
const starterDir = ".codedrill-starter"

// shortcut: only the languages the built-in drills use, add a name here when a
// drill needs another language.
var noLintLanguages = []string{"c", "cpp", "go", "python"}

var helperFiles = []string{
	"pace", "p", "run", "t", "submit", "s", "back", "info", "i", "diff", "d", "match", "m", "volume", "v",
	"start-editor.sh", "start-terminal.sh", "layout.kdl",
	".sprint_start", ".starter_code", starterDir, editorShimDir, helixDir, ".codedrill-music.sock", backMarker,
}

const defaultLogoRGB = "127;160;90"

func NewSessionWithOptions(d drill.Drill, pb time.Duration, logoRGB string, opts Options) (_ *Session, err error) {
	required, optional, err := d.StudentPaths()
	if err != nil {
		return nil, err
	}
	starterFiles, err := d.StarterFileMap()
	if err != nil {
		return nil, err
	}
	student := make(map[string]bool)
	reservedPaths := append(helperFiles[:len(helperFiles):len(helperFiles)], "PROBLEM.md", "solution", "drill.json")
	for _, name := range append(append([]string(nil), required...), optional...) {
		for _, reserved := range reservedPaths {
			if name == reserved || strings.HasPrefix(name, reserved+string(filepath.Separator)) || strings.HasPrefix(reserved, name+string(filepath.Separator)) {
				return nil, fmt.Errorf("student file %q clashes with reserved path %q", name, reserved)
			}
		}
		student[name] = true
	}
	tempDir, err := os.MkdirTemp("", "codedrill-*")
	if err != nil {
		return nil, fmt.Errorf("create temp workspace: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(tempDir)
		}
	}()

	if d.Dir != "" {
		if err := copyDrillDir(d.Dir, tempDir, student); err != nil {
			return nil, fmt.Errorf("copy drill files: %w", err)
		}
	}

	for name, content := range d.ExtraFiles {
		if student[filepath.Clean(name)] {
			continue
		}
		if err := writeWorkspaceFile(tempDir, name, []byte(content), 0755); err != nil {
			return nil, fmt.Errorf("write extra file %q: %w", name, err)
		}
	}

	for _, name := range required {
		var content []byte
		if starter, ok := starterFiles[name]; ok {
			content = []byte(starter)
		}
		if err := writeWorkspaceFile(tempDir, name, content, 0644); err != nil {
			return nil, fmt.Errorf("create student file: %w", err)
		}
	}

	reserved := helperFiles
	if d.Description != "" {
		reserved = append(reserved[:len(reserved):len(reserved)], "PROBLEM.md")
	}
	for _, name := range reserved {
		if _, err := os.Lstat(filepath.Join(tempDir, name)); err == nil {
			return nil, fmt.Errorf("drill file %q clashes with a workspace helper", name)
		}
	}

	sess := &Session{
		SessionName: fmt.Sprintf("codedrill-%d", time.Now().UnixMilli()),
		Workspace:   tempDir,
		EntryFile:   d.EntryFile,
		TestCommand: d.TestCommand,
		StartTime:   time.Now(),
		drill:       d,
		pb:          pb,
		logoRGB:     logoRGB,
		noLint:      opts.NoLint,
	}
	defer func() {
		if err != nil && sess.referenceDir != "" {
			_ = os.RemoveAll(sess.referenceDir)
		}
	}()
	if opts.ReferenceOptions != nil {
		sess.recordLabel = mode.RecordLabel(opts.ReferenceOptions.RecordMode()) + " PB"
		if err := sess.writeReferenceSession(opts.ReferenceOptions, opts.ReferenceVariant); err != nil {
			return nil, fmt.Errorf("write reference session policy: %w", err)
		}
	}
	sess.typingPack = sessionTypingPack()
	if err := sess.writeHelpers(); err != nil {
		return nil, fmt.Errorf("write workspace helpers: %w", err)
	}
	return sess, nil
}

func copyDrillDir(src, dst string, student map[string]bool) error {
	return filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if name == "." && !entry.IsDir() {
			return fmt.Errorf("source is not a directory: %s", path)
		}
		if name == "." || name == "drill.json" {
			return nil
		}
		// A bundled reference solution must stay out of the sprint workspace.
		if name == "solution" && entry.IsDir() {
			return fs.SkipDir
		}
		if student[name] {
			if entry.IsDir() || !entry.Type().IsRegular() {
				return fmt.Errorf("student path is not a regular file: %s", name)
			}
			return nil
		}
		if entry.IsDir() {
			return os.MkdirAll(filepath.Join(dst, name), 0755)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("unsupported source file: %s", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return writeWorkspaceFile(dst, name, data, 0755)
	})
}

func writeWorkspaceFile(root, name string, data []byte, mode os.FileMode) error {
	if !filepath.IsLocal(name) || filepath.Clean(name) == "." {
		return fmt.Errorf("invalid workspace filename: %q", name)
	}
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, data, mode)
}

// shellQuote wraps s in single quotes so bash treats it as one literal word.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func bashShebang() string {
	if runtime.GOOS == "android" && filepath.IsAbs(os.Getenv("PREFIX")) {
		return "#!" + filepath.Join(os.Getenv("PREFIX"), "bin", "bash") + "\n"
	}
	return "#!/usr/bin/env bash\n"
}

// script builds a helper that runs from the workspace with the given
// variables set. vars alternates name, value.
func script(body string, vars ...string) []byte {
	var b strings.Builder
	b.WriteString(bashShebang() + "cd \"$(dirname \"$0\")\" || exit 1\n")
	for i := 0; i+1 < len(vars); i += 2 {
		fmt.Fprintf(&b, "%s=%s\n", vars[i], shellQuote(vars[i+1]))
	}
	b.WriteString(body)
	return []byte(b.String())
}

func ms(d time.Duration) string { return strconv.FormatInt(d.Milliseconds(), 10) }

const paceBody = `fmt_ms() {
  if [ "$1" -ge 60000 ]; then
    printf '%dm %02d.%03ds' $(($1 / 60000)) $(($1 % 60000 / 1000)) $(($1 % 1000))
  else
    printf '%d.%03ds' $(($1 / 1000)) $(($1 % 1000))
  fi
}

now_ms() {
  local t
  t=$(date +%s%3N 2>/dev/null)
  case "$t" in
    *N*)
      if command -v python3 >/dev/null 2>&1; then
        t=$(python3 -c 'import time; print(int(time.time()*1000))')
      else
        t=$(($(date +%s) * 1000))
      fi
      ;;
  esac
  echo "$t"
}

pace_line() {
  [ -f .sprint_start ] || return 1
  local elapsed=$(( $(now_ms) - $(cat .sprint_start) ))
  local rank candidate cutoff comparison
  for target in $RANK_TARGETS; do
    IFS=: read -r candidate cutoff comparison <<< "$target"
    if [ "$cutoff" -eq 0 ] || [ "$elapsed" "$comparison" "$cutoff" ]; then
      rank=$candidate
    fi
  done
  local ref=$PB_MS label=PB
  if [ "$ref" -le 0 ]; then ref=$TOP_MS label="$TOP_RANK pace"; fi
  local color='\033[1;32m' delta
  if [ "$elapsed" -lt "$ref" ]; then
    delta="-$(fmt_ms $((ref - elapsed))) vs $label"
  else
    delta="+$(fmt_ms $((elapsed - ref))) vs $label"
    color='\033[1;33m'
  fi
  printf "${color}pace %s  %s rank  (%s)\033[0m" "$(fmt_ms "$elapsed")" "$rank" "$delta"
}

case "$1" in
  -w|--watch|watch)
    printf '\033[?25l'
    trap 'printf "\033[?25h\033[0m\n"' EXIT
    trap 'exit 0' INT TERM
    while true; do
      printf '\r\033[K'
      pace_line
      sleep 0.1
    done
    ;;
  *)
    pace_line && echo
    ;;
esac
`

const runBody = `./pace
START=$(date +%s%N 2>/dev/null)
eval "$TEST_CMD"
STATUS=$?
END=$(date +%s%N 2>/dev/null)
ELAPSED=""
case "$START" in *N*) ;; *) ELAPSED=" ($(( (END - START) / 1000000 ))ms)" ;; esac
if [ $STATUS -eq 0 ]; then
  echo -e "\033[1;32mPASS${ELAPSED}\033[0m  s to submit"
else
  echo -e "\033[1;31mFAIL (exit $STATUS)\033[0m  i for the problem"
fi
exit $STATUS
`

const submitBody = `if [ -n "$ZELLIJ_SESSION_NAME" ] && command -v zellij >/dev/null 2>&1; then
  zellij kill-session "$ZELLIJ_SESSION_NAME" >/dev/null 2>&1
fi
exit 0
`

const backBody = `if [ -z "$ZELLIJ_SESSION_NAME" ] || ! command -v zellij >/dev/null 2>&1; then
  echo 'back is only available in a Zellij drill session.' >&2
  exit 1
fi
: > ` + backMarker + ` || exit 1
if ! zellij kill-session "$ZELLIJ_SESSION_NAME"; then
  rm -f ` + backMarker + `
  exit 1
fi
`

const infoBody = `if [ ! -f PROBLEM.md ]; then
  echo "$TITLE"
elif command -v glow >/dev/null 2>&1; then
  glow -s dark PROBLEM.md
elif command -v bat >/dev/null 2>&1; then
  bat --paging=never PROBLEM.md
else
  cat PROBLEM.md
fi
`

// The workspace is on PATH, so a bare "diff" would call this script again.
const diffBody = `STARTER=.starter_code
STARTER_DIR=` + starterDir + `

find_bin() {
  local p
  for p in $(type -aP "$1"); do
    [ "$p" -ef "./$1" ] || { echo "$p"; return; }
  done
}

case "$1" in
  -r|--reset|reset)
    baseline="empty"
    if [ -d "$STARTER_DIR" ]; then
      baseline="starter"
    fi
    resp=y
    if [ "$2" != "-y" ]; then
      read -r -p "Reset all student files to the $baseline baseline? [y/N] " resp
    fi
    case "$resp" in
      [yY]|[yY][eE][sS])
        for file in "${STUDENT_FILES[@]}" "${OPTIONAL_STUDENT_FILES[@]}"; do
          path=$file
          while true; do
            if [ -L "$path" ]; then
              printf 'Cannot reset through symbolic link: %s\n' "$path" >&2
              exit 1
            fi
            [ "$path" = "${path%/*}" ] && break
            path=${path%/*}
          done
          if [ -e "$file" ] && [ ! -f "$file" ]; then
            printf 'Cannot reset non-file: %s\n' "$file" >&2
            exit 1
          fi
        done
        for file in "${STUDENT_FILES[@]}"; do
          rm -f -- "$file" && mkdir -p -- "$(dirname -- "$file")" || exit 1
          if [ -f "$STARTER_DIR/$file" ]; then
            cp -- "$STARTER_DIR/$file" "$file" || exit 1
          else
            : > "$file" || exit 1
          fi
        done
        for file in "${OPTIONAL_STUDENT_FILES[@]}"; do
          rm -f -- "$file" || exit 1
        done
        echo "Reset student files to the $baseline baseline."
        ;;
      *) echo "Cancelled." ;;
    esac
    exit 0
    ;;
esac

if cmp -s "$STARTER" "$ENTRY"; then
  echo "No changes in $ENTRY yet."
  exit 0
fi

echo -e "\033[1;36mChanges in $ENTRY:\033[0m"
GIT=$(find_bin git)
DIFF=$(find_bin diff)
if [ -n "$GIT" ]; then
  "$GIT" --no-pager diff --no-index --color=always -- "$STARTER" "$ENTRY" | tail -n +5
elif [ -n "$DIFF" ]; then
  "$DIFF" -u "$STARTER" "$ENTRY" | tail -n +3
else
  echo "Neither git nor diff is installed."
fi
exit 0
`

// matchBody prints the reference score. It calls the codedrill binary that
// started the sprint, so it works without a global install. Only the score
// lines are read; reference source never reaches the terminal.
const matchBody = `match_output() {
  local out status score tokens first line
  local -a session_args=()
  if [ -n "$POLICY" ]; then
    session_args=(--session "$POLICY")
  fi
  out=$("$CODEDRILL" match "$DRILL" --workspace "$WORKSPACE" "${session_args[@]}" 2>&1)
  status=$?
  if [ "$status" -ne 0 ]; then
    out=${out#codedrill: }
    printf 'match: %s' "${out:-comparison failed}"
    return 1
  fi
  score="" tokens="" first=""
  while IFS= read -r line; do
    case "$line" in
      "Score: "*) score=${line#Score: } ;;
      "Tokens: "*) tokens=${line#Tokens: } ;;
      "First difference: "*) first=${line#First difference: } ;;
    esac
  done <<< "$out"
  printf 'match %s | %s' "${score:-unknown}" "${tokens:-unknown}"
  if [ -n "$first" ]; then
    printf ' | %s' "$first"
  fi
  return 0
}

case "$1" in
  -w|--watch|watch)
    printf '\033[?25l'
    trap 'printf "\033[?25h\033[0m\n"' EXIT
    trap 'exit 0' INT TERM
    while true; do
      printf '\r\033[K'
      match_output
      sleep 0.5
    done
    ;;
  "")
    match_output
    status=$?
    echo
    exit "$status"
    ;;
  -v|--view|view)
    exec "$CODEDRILL" reference-view --session "$POLICY" --open
    ;;
  -p|--pane)
    exec "$CODEDRILL" reference-view --session "$POLICY" --toggle-pane
    ;;
  -d|--diff)
    exec "$CODEDRILL" reference-diff --session "$POLICY"
    ;;
  *)
    echo 'm: unknown option; use m, m -w, m -v, m -p, or m -d' >&2
    exit 2
    ;;
esac
`

// executablePath is the codedrill binary the helpers call. It falls back to
// PATH when the running executable cannot be named. It is a variable so tests
// can point generated helpers at a stub.
var executablePath = func() string {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return "codedrill"
	}
	if abs, err := filepath.Abs(exe); err == nil {
		return abs
	}
	return exe
}

const shellFunction = `exec_shell() {
  if command -v "$SHELL_CMD" >/dev/null 2>&1; then
    exec "$SHELL_CMD"
  fi
  echo -e "\033[1;31mShell '$SHELL_CMD' not found in PATH.\033[0m"
  echo "Set one with: codedrill config shell bash."
  exec bash
}
`

const editorBody = `export CODEDRILL_TYPING_PACK
` + shellFunction + `

if ! command -v "${EDITOR_CMD%% *}" >/dev/null 2>&1; then
  echo -e "\033[1;31mEditor '$EDITOR_CMD' not found in PATH.\033[0m"
  echo "Set one with: codedrill config editor <name>, or export CODEDRILL_EDITOR."
  exec_shell
fi
if [ "$TYPING_SOUNDS" = 1 ]; then
  "$CODEDRILL" __typing-sound-editor $EDITOR_CMD "$ENTRY"
else
  $EDITOR_CMD "$ENTRY"
fi
if [ "$AUTO_SUBMIT" = 1 ]; then
  exec ./submit
fi
echo -e "\033[1;33mEditor closed.\033[0m Reopen it with: $EDITOR_CMD $ENTRY"
if [ "$TYPING_SOUNDS" = 1 ]; then
  export PATH="$PWD/.codedrill-editor:$PATH"
fi
exec_shell
`

const terminalBody = `export PATH=".:$PATH"
if [ -d .codedrill-editor ]; then
  export PATH="$PWD/.codedrill-editor:$PATH"
fi
` + shellFunction + `

clear
columns=$(tput cols 2>/dev/null || echo 40)
if [ "${#TITLE}" -gt "$columns" ]; then TITLE="${TITLE:0:$((columns-1))}…"; fi
printf '\033[38;2;%sm%s\n\033[1mcodedrill\033[0m\n' "$LOGO_RGB" "$CROC"
echo "$TITLE"
echo -e "\033[0;37m$PB_LABEL: $PB\033[0m"
echo
echo -e "\033[1;32mt  run tests\033[0m"
echo 'p  pace   p -w watch'
echo 'd  diff   d -r reset'
echo 'm  match  m -w watch'
[ -n "$REFERENCE_HELP" ] && echo "$REFERENCE_HELP"
echo 'i  problem'
echo 'v  volume (music / SFX)'
echo -e "\033[1;36ms  submit\033[0m"
echo 'back  briefing (quit without saving)'
echo "$HINT"
echo
exec_shell
`

type helperFile struct {
	name string
	data []byte
	mode os.FileMode
}

func (s *Session) writeHelpers() error {
	d := s.drill
	required, optional, err := d.StudentPaths()
	if err != nil {
		return err
	}
	starterFiles, err := d.StarterFileMap()
	if err != nil {
		return err
	}
	var entryStarter []byte
	if content, ok := starterFiles[filepath.Clean(s.EntryFile)]; ok {
		entryStarter = []byte(content)
	}
	studentFiles := shellArray("STUDENT_FILES", required) + shellArray("OPTIONAL_STUDENT_FILES", optional)
	targets := drill.RankTargets(d)
	var paceTargets []string
	for _, target := range targets {
		comparison := "-lt"
		if target.Inclusive {
			comparison = "-le"
		}
		paceTargets = append(paceTargets, target.Rank+":"+ms(target.Time)+":"+comparison)
	}
	top := targets[len(targets)-1]

	title := d.Title
	if title == "" {
		title = d.ID
	}
	pb := "None yet"
	pbLabel := s.recordLabel
	if pbLabel == "" {
		pbLabel = "PB"
	}
	if s.pb > 0 {
		pb = storage.FormatDuration(s.pb)
	}
	autoSubmit, hint := "0", "Auto-submit off."
	if d.AutoSubmit {
		autoSubmit, hint = "1", "Close the editor to submit."
	}
	editor := DetectEditor()
	shell := DetectShell()
	ws := s.Workspace
	logo := s.logoRGB
	referenceHelp := ""
	if policy, err := LoadReferenceSession(s.referencePolicy); err == nil && policy.Options.ShowReference {
		referenceHelp = "m -v  reference peek (Alt+v)\nm -p  reference beside editor (Alt+b)\nm -d  normalized reference diff\nFocus reference to scroll/Tab files; q closes it."
	}
	if logo == "" {
		logo = defaultLogoRGB
	}

	typingSounds := typingSoundsFlag(s.typingPack)
	layout := fmt.Sprintf(`layout {
    pane split_direction="vertical" {
        pane command="bash" {
            args %s
            size "60%%"
        }
        pane command="bash" {
            args %s
            size "40%%"
        }
    }
}
`, strconv.Quote(filepath.Join(ws, "start-editor.sh")), strconv.Quote(filepath.Join(ws, "start-terminal.sh")))
	if s.referencePolicy != "" {
		layout += s.referenceKeybind()
	}
	files := []helperFile{
		{".sprint_start", []byte(strconv.FormatInt(s.StartTime.UnixMilli(), 10)), 0644},
		{".starter_code", entryStarter, 0644},
		{"pace", script(paceBody, "RANK_TARGETS", strings.Join(paceTargets, " "), "TOP_MS", ms(top.Time), "TOP_RANK", top.Rank, "PB_MS", ms(s.pb)), 0755},
		{"run", script(runBody, "TEST_CMD", s.resolveRunCommand()), 0755},
		{"submit", script(submitBody), 0755}, {"info", script(infoBody, "TITLE", title), 0755},
		{"back", script(backBody), 0755},
		{"diff", script(studentFiles+diffBody, "ENTRY", s.EntryFile), 0755},
		{"match", script(matchBody, "CODEDRILL", executablePath(), "DRILL", d.ID, "WORKSPACE", ws, "POLICY", s.referencePolicy), 0755},
		{"volume", script(`export CODEDRILL_MUSIC_SOCKET="$MUSIC_SOCKET"
exec "$CODEDRILL" volume "$@"`, "CODEDRILL", executablePath(), "MUSIC_SOCKET", s.MusicSocket()), 0755},
		{"start-editor.sh", script(editorBody, "CODEDRILL", executablePath(), "EDITOR_CMD", editor, "ENTRY", d.InitialFile(), "AUTO_SUBMIT", autoSubmit, "SHELL_CMD", shell, "TYPING_SOUNDS", typingSounds, "CODEDRILL_TYPING_PACK", s.typingPack), 0755},
		{"start-terminal.sh", script(terminalBody, "LOGO_RGB", logo, "CROC", CrocArt, "TITLE", title, "PB", pb, "PB_LABEL", pbLabel, "HINT", hint, "SHELL_CMD", shell, "REFERENCE_HELP", referenceHelp), 0755},
		{"layout.kdl", []byte(layout), 0644},
	}
	if d.Description != "" {
		category := d.Category
		if category == "" {
			category = "Custom"
		}
		difficulty := d.Difficulty
		if difficulty == "" {
			difficulty = "easy"
		}
		problem := fmt.Sprintf("# %s\n\n- **Category:** %s\n- **Language:** %s\n- **Difficulty:** %s\n\n%s\n",
			title, category, d.Language, difficulty, d.Description)
		files = append(files, helperFile{"PROBLEM.md", []byte(problem), 0644})
	}

	for _, f := range files {
		if err := os.WriteFile(filepath.Join(ws, f.name), f.data, f.mode); err != nil {
			return err
		}
	}
	for name, content := range starterFiles {
		if err := writeWorkspaceFile(filepath.Join(ws, starterDir), name, []byte(content), 0644); err != nil {
			return err
		}
	}
	if s.noLint {
		if err := writeNoLintConfig(ws); err != nil {
			return err
		}
	}
	if typingSounds == "1" {
		if err := writeEditorShim(s.Workspace, editor, executablePath(), s.typingPack); err != nil {
			return err
		}
	}
	for short, long := range map[string]string{"p": "pace", "t": "run", "s": "submit", "i": "info", "d": "diff", "m": "match", "v": "volume"} {
		if err := os.Symlink(long, filepath.Join(ws, short)); err != nil {
			if err := os.WriteFile(filepath.Join(ws, short), []byte(bashShebang()+"exec \"$(dirname \"$0\")/"+long+"\" \"$@\"\n"), 0755); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeNoLintConfig(workspace string) error {
	var b strings.Builder
	for _, name := range noLintLanguages {
		b.WriteString("[[language]]\nname = " + strconv.Quote(name) + "\nlanguage-servers = []\n\n")
	}
	dir := filepath.Join(workspace, helixDir)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "languages.toml"), []byte(b.String()), 0644)
}

// writeEditorShim creates a shim named after the editor command. The pane
// shells put this directory on PATH, so a later "hx other.cpp" typed after the
// editor exits still runs through __typing-sound-editor. The shell itself is
// not observed, so its own keystrokes stay silent.
func writeEditorShim(workspace, editor, codedrill, pack string) error {
	fields := strings.Fields(editor)
	if len(fields) == 0 {
		return nil
	}
	editorPath, err := exec.LookPath(fields[0])
	if err != nil {
		return nil
	}
	name := filepath.Base(editorPath)
	for _, helper := range helperFiles {
		if name == "" || name == "." || name == ".." || name == "codedrill" || name == helper {
			return nil
		}
	}
	dir := filepath.Join(workspace, editorShimDir)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString(bashShebang())
	b.WriteString("export CODEDRILL_TYPING_PACK=" + shellQuote(pack) + "\n")
	b.WriteString("exec ")
	b.WriteString(shellQuote(codedrill))
	b.WriteString(" __typing-sound-editor ")
	b.WriteString(shellQuote(editorPath))
	for _, arg := range fields[1:] {
		b.WriteString(" ")
		b.WriteString(shellQuote(arg))
	}
	b.WriteString(` "$@"` + "\n")
	return os.WriteFile(filepath.Join(dir, name), []byte(b.String()), 0755)
}

func (s *Session) MusicSocket() string {
	return filepath.Join(s.Workspace, ".codedrill-music.sock")
}

func (s *Session) BackRequested() bool {
	_, err := os.Stat(filepath.Join(s.Workspace, backMarker))
	return err == nil
}

func (s *Session) Cleanup() {
	if s.SessionName != "" {
		_ = exec.Command("zellij", "kill-session", s.SessionName).Run()
	}
	if s.Workspace != "" {
		_ = os.RemoveAll(s.Workspace)
	}
	if s.referenceDir != "" {
		_ = os.RemoveAll(s.referenceDir)
	}
}

// DetectShell is the shell the Zellij panes hand the terminal to after their
// helper script finishes. It comes from config.json and defaults to bash.
func DetectShell() string {
	cfg, _ := storage.LoadConfig()
	return cfg.ShellName()
}

func DetectEditor() string {
	cfg, _ := storage.LoadConfig()
	if cfg.Editor != "" {
		if _, err := exec.LookPath(cfg.Editor); err == nil {
			return cfg.Editor
		}
	}
	if env := os.Getenv("CODEDRILL_EDITOR"); env != "" {
		return env
	}
	for _, name := range []string{"hx", "nvim", "vim", "emacs", "micro"} {
		if _, err := exec.LookPath(name); err == nil {
			return name
		}
	}
	if env := os.Getenv("EDITOR"); env != "" {
		return env
	}
	if env := os.Getenv("VISUAL"); env != "" {
		return env
	}
	if _, err := exec.LookPath("nano"); err == nil {
		return "nano"
	}
	return "vim"
}

func sessionTypingPack() string {
	cfg, _ := storage.LoadConfig()
	if cfg.TypingSoundsOn() && cfg.Typing.RandomPackPerDrill {
		return typingsound.Catalog[rand.IntN(len(typingsound.Catalog))].ID
	}
	return ""
}

func zellijCmd(name, layout, directory string) *exec.Cmd {
	cmd := exec.Command("zellij", "attach", "-c", name, "options", "--default-layout", layout)
	cmd.Dir = directory
	return cmd
}

// typingSoundsFlag says whether the editor session should run through the
// typing-sound wrapper. The prototype environment variable wins, so the
// diagnostic mode keeps working when the saved pack is silent.
func typingSoundsFlag(pack string) string {
	if os.Getenv("CODEDRILL_TYPING_SOUNDS") == "prototype" {
		return "1"
	}
	cfg, _ := storage.LoadConfig()
	if !cfg.TypingSoundsOn() {
		return "0"
	}
	if pack == "" {
		pack = cfg.TypingPackID()
	}
	if pack == typingsound.PrototypePackID {
		return "1"
	}
	if _, ok := typingsound.FindPack(pack); ok {
		return "1"
	}
	return "0"
}

func (s *Session) GetSprintCmd() *exec.Cmd {
	if _, err := exec.LookPath("zellij"); err == nil {
		return zellijCmd(s.SessionName, filepath.Join(s.Workspace, "layout.kdl"), s.Workspace)
	}

	args := strings.Fields(DetectEditor())
	file := filepath.Join(s.Workspace, s.drill.InitialFile())
	if typingSoundsFlag(s.typingPack) == "1" {
		cmd := exec.Command(executablePath(), append([]string{"__typing-sound-editor"}, append(args, file)...)...)
		cmd.Dir = s.Workspace
		cmd.Env = append(os.Environ(), "CODEDRILL_TYPING_PACK="+s.typingPack)
		return cmd
	}
	cmd := exec.Command(args[0], append(args[1:], file)...)
	cmd.Dir = s.Workspace
	return cmd
}

func (s *Session) resolveRunCommand() string {
	d := s.drill
	d.EntryFile = s.EntryFile
	required, optional, err := d.StudentPaths()
	if err != nil {
		return "echo 'Invalid student file policy.' >&2; false"
	}
	cmd := strings.TrimSpace(s.TestCommand)
	if cmd == "" {
		cmd = s.fallbackRunCommand()
	}
	if d.IsPreset && strings.EqualFold(d.Language, "cpp") {
		cmd = builtinCppHeaderCheck + cmd + "\nfi"
	}
	check, end := "", ""
	category := drill.CategoryOf(d)
	if d.IsPreset && (strings.HasPrefix(category, "42/rank ") || strings.HasPrefix(category, "42/Exam ")) {
		compiler, language := "gcc", "c"
		if strings.EqualFold(d.Language, "cpp") {
			compiler, language = "g++", "c++"
		}
		check = fmt.Sprintf(examCompilerCheck, compiler, language)
		end = "\nfi"
	}
	return check + shellArray("CODEDRILL_STUDENT_FILES", append(required, optional...)) + `codedrill_has_work=0
for codedrill_student_file in "${CODEDRILL_STUDENT_FILES[@]}"; do
  if [ -f "$codedrill_student_file" ] && grep -q '[^[:space:]]' -- "$codedrill_student_file"; then
    if [ -f "` + starterDir + `/$codedrill_student_file" ] && cmp -s -- "` + starterDir + `/$codedrill_student_file" "$codedrill_student_file"; then
      continue
    fi
    codedrill_has_work=1
    break
  fi
done
if [ "$codedrill_has_work" = 0 ]; then
  echo 'Write your implementation before running tests.' >&2
  false
else
` + cmd + "\nfi" + end
}

// GCC can load an old .gch instead of the edited header, including .gch directories.
const builtinCppHeaderCheck = `if ! (
  set -o pipefail
  find . -name '*.gch.disabled*' -prune -o -name '*.gch' -prune -print0 |
  while IFS= read -r -d '' codedrill_pch; do
    codedrill_disabled="$codedrill_pch.disabled"
    while [ -e "$codedrill_disabled" ] || [ -L "$codedrill_disabled" ]; do
      codedrill_disabled="$codedrill_disabled.disabled"
    done
    if ! mv -- "$codedrill_pch" "$codedrill_disabled"; then
      printf 'Could not move precompiled header %s aside.\n' "$codedrill_pch" >&2
      exit 1
    fi
    printf 'Moved %s to %s: GCC can load a stale precompiled header instead of your current source.\n' "$codedrill_pch" "$codedrill_disabled"
  done
); then
  echo 'Cannot run this drill: could not move precompiled headers aside in the workspace. Compilation stopped.' >&2
  false
else
`

// The supplied subjects do not specify flags or a language standard.
const examCompilerCheck = `codedrill_compiler=%[1]s
codedrill_banner=$("$codedrill_compiler" --version 2>/dev/null)
codedrill_version=$("$codedrill_compiler" -dumpfullversion -dumpversion 2>/dev/null)
codedrill_macros=$("$codedrill_compiler" -dM -E -x %[2]s /dev/null 2>/dev/null)
if ! printf '%%s\n' "$codedrill_banner" | head -n 1 | grep -Eiq 'gcc|g\+\+' ||
   ! printf '%%s\n' "$codedrill_macros" | grep -q '^#define __GNUC__ ' ||
   printf '%%s\n' "$codedrill_macros" | grep -Eq '^#define (__clang__|__INTEL_COMPILER|__INTEL_LLVM_COMPILER) '; then
  echo "Cannot run this drill: $codedrill_compiler must be GCC and available on PATH." >&2
  false
else
  printf 'Compiler: %%s\n' "${codedrill_banner%%%%$'\n'*}"
  if [ "$codedrill_version" != 16.2.1 ]; then
    echo "WARNING: $codedrill_compiler $codedrill_version differs from the school C compiler GCC 16.2.1." >&2
  fi
  if [ "$codedrill_compiler" = g++ ]; then
    echo "WARNING: School g++ version and C++ standard are unconfirmed; this uses the local compiler default." >&2
  fi
`

func (s *Session) fallbackRunCommand() string {
	f := shellQuote(s.EntryFile)
	switch filepath.Ext(s.EntryFile) {
	case ".c":
		return fmt.Sprintf("if grep -q 'main(' %[1]s; then gcc -Wall -Wextra -Werror %[1]s -o a.out && ./a.out; else gcc -Wall -Wextra -Werror -c %[1]s; fi", f)
	case ".cpp", ".cc":
		return fmt.Sprintf("if grep -q 'main(' %[1]s; then g++ -Wall -Wextra -Werror %[1]s -o a.out && ./a.out; else g++ -Wall -Wextra -Werror -c %[1]s; fi", f)
	case ".go":
		return fmt.Sprintf("if grep -q 'func main(' %[1]s; then go run %[1]s; else [ -f go.mod ] || go mod init drill >/dev/null 2>&1; go test -v; fi", f)
	case ".rs":
		return fmt.Sprintf("if [ -f Cargo.toml ]; then cargo test; elif grep -q 'fn main(' %[1]s; then rustc %[1]s -o a.out && ./a.out; else rustc --test %[1]s -o a.out && ./a.out; fi", f)
	case ".py":
		return fmt.Sprintf("if ls test_*.py >/dev/null 2>&1; then python3 -m unittest discover -s . -p 'test_*.py'; else python3 %s; fi", f)
	case ".js":
		return "node " + f
	case ".ts":
		return fmt.Sprintf("if command -v bun >/dev/null 2>&1; then bun run %[1]s; elif command -v tsx >/dev/null 2>&1; then tsx %[1]s; elif command -v deno >/dev/null 2>&1; then deno run %[1]s; else node %[1]s; fi", f)
	case ".sh":
		return "bash " + f
	}
	return fmt.Sprintf("echo %s", shellQuote("No test command defined for "+s.EntryFile))
}

var testTimeout = 15 * time.Second

// RunTests runs the drill's test command in the workspace and reports whether
// it passed, along with its combined output.
func (s *Session) RunTests() (bool, string) {
	s.Submits++
	cmdStr := s.resolveRunCommand()

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "bash", "-c", cmdStr)
	cmd.Dir = s.Workspace
	configureTestProcess(cmd)
	cmd.WaitDelay = 250 * time.Millisecond

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	output := stdout.String()
	if stderr.Len() > 0 {
		if output != "" {
			output += "\n"
		}
		output += stderr.String()
	}

	if ctx.Err() == context.DeadlineExceeded {
		msg := fmt.Sprintf("Timed out after %s. Check for infinite loops or blocking reads.", testTimeout)
		if output != "" {
			msg += "\n\nOutput before the timeout:\n" + output
		}
		return false, msg
	}
	if err == nil {
		if output == "" {
			output = fmt.Sprintf("%s exited 0.", cmdStr)
		}
		return true, output
	}
	if output == "" {
		output = fmt.Sprintf("%s failed: %v", cmdStr, err)
	}
	return false, output
}
