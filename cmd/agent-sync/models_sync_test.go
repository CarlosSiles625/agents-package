package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"agent-sync/internal/state"
)

const worktreeOld = "opencode-go/hy4#high"
const worktreeNew = "other/new#low"

func worktreeModelDoc(ref string) string {
	return "---\r\nmodel: '" + ref + "'  # keep\r\n---\r\n"
}

func worktreeFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, contents := range files {
		e2eWrite(t, filepath.Join(dir, rel), contents)
	}
	return dir
}

func TestWorktreeModelSetGlobal(t *testing.T) {
	files := map[string]string{
		"agents/alpha.md": worktreeModelDoc(worktreeOld),
		"agents/beta.md":  worktreeModelDoc(worktreeOld),
		"agents/gamma.md": worktreeModelDoc("opencode-go/hy4#low"),
		"AGENTS.md": "Use `Hy4`, `hy4`, and `hy4#high`; leave `opencode-go/hy4#low` and `Sonnet`.\r\n" +
			"Migrated from " + worktreeOld + " → provider/model\r\n" +
			"Needs `opencode-go/hy4` or Hy4 `#high`\r\n",
		"skills/x/SKILL.md": "| alpha | `" + worktreeOld + "` |",
		"README.md":         worktreeOld + " Hy4\n",
	}
	dir := worktreeFixture(t, files)
	stateDir := filepath.Join(dir, "nonexistent-state")
	// Explicit --worktree takes precedence over --target, even after operands.
	args := []string{"models", "set", "alpha", worktreeNew, "--worktree", dir, "--offline", "--target", filepath.Join(dir, "not-a-target"), "--state", stateDir}
	code, out, errOut := e2eRun(t, append(args, "--dry-run")...)
	if code != 0 || errOut != "" {
		t.Fatalf("dry-run: %d, %s, %s", code, out, errOut)
	}
	for _, want := range []string{"agents/alpha.md:2  " + worktreeOld, "agents/beta.md:2  " + worktreeOld,
		"AGENTS.md:1  Hy4 -> " + worktreeNew, "review: AGENTS.md:1  hy4 (bare ref)",
		"review: AGENTS.md:1  hy4#high (bare ref)", "review: AGENTS.md:2", "(missing variant)",
		"AGENTS.md:3  Hy4 `#high` -> " + worktreeNew,
		"skills/x/SKILL.md:1  " + worktreeOld,
		// README.md is in the model-sync scope: the exact ref and the display
		// alias are rewritten, like any other worktree file.
		"README.md:1  " + worktreeOld, "README.md:1  Hy4 -> " + worktreeNew,
		"would update 7 reference(s) in 5 file(s); 4 for review"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run missing %q:\n%s", want, out)
		}
	}
	for rel, want := range files {
		if got := e2eRead(t, filepath.Join(dir, rel)); got != want {
			t.Fatalf("dry-run changed %s: %q", rel, got)
		}
	}
	if code, _, errOut := e2eRun(t, args...); code != 0 {
		t.Fatalf("set: %d, %s", code, errOut)
	}
	files["agents/alpha.md"], files["agents/beta.md"] = worktreeModelDoc(worktreeNew), worktreeModelDoc(worktreeNew)
	files["AGENTS.md"] = "Use `" + worktreeNew + "`, `hy4`, and `hy4#high`; leave `opencode-go/hy4#low` and `Sonnet`.\r\n" +
		"Migrated from " + worktreeOld + " → provider/model\r\n" +
		"Needs `opencode-go/hy4` or " + worktreeNew + "\r\n"
	files["skills/x/SKILL.md"] = "| alpha | `" + worktreeNew + "` |"
	files["README.md"] = worktreeNew + " " + worktreeNew + "\n"
	if code, out, errOut := e2eRun(t, args...); code != 0 || !strings.Contains(out, "nothing to do") || errOut != "" {
		t.Fatalf("repeated set: %d, %s, %s", code, out, errOut)
	}
	for rel, want := range files {
		if got := e2eRead(t, filepath.Join(dir, rel)); got != want {
			t.Errorf("%s = %q, want %q", rel, got, want)
		}
	}
	for _, path := range []string{stateDir, filepath.Join(dir, "not-a-target")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("unexpected state or installed target: %s (%v)", path, err)
		}
	}
}

func TestWorktreeModelSetOpusAliases(t *testing.T) {
	const prose = "Uses `opus`\r\nUses Opus 5.5\r\nThe profile inherits from Opus\r\n"
	dir := worktreeFixture(t, map[string]string{"agents/alpha.md": worktreeModelDoc("claude-agent/opus#high"), "AGENTS.md": prose})
	args := []string{"models", "set", "alpha", worktreeNew, "--worktree", dir, "--offline", "--state", filepath.Join(dir, "no-state")}
	code, out, errOut := e2eRun(t, append(args, "--dry-run")...)
	if code != 0 || errOut != "" || !strings.Contains(out, "review: AGENTS.md:1  opus (bare ref)") ||
		!strings.Contains(out, "review: AGENTS.md:2  Opus (version suffix)") ||
		!strings.Contains(out, "AGENTS.md:3  Opus -> "+worktreeNew) {
		t.Fatalf("dry-run: %d, %s, %s", code, out, errOut)
	}
	if code, _, errOut := e2eRun(t, args...); code != 0 || errOut != "" {
		t.Fatalf("set: %d, %s", code, errOut)
	}
	if got, want := e2eRead(t, filepath.Join(dir, "AGENTS.md")), strings.Replace(prose, "from Opus", "from "+worktreeNew, 1); got != want {
		t.Fatalf("AGENTS.md = %q, want %q", got, want)
	}
}

func TestWorktreeModelSetNoOp(t *testing.T) {
	doc := worktreeModelDoc(worktreeNew)
	dir := worktreeFixture(t, map[string]string{"agents/alpha.md": doc})
	path := filepath.Join(dir, "agents/alpha.md")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	code, out, errOut := e2eRun(t, "models", "set", "alpha", worktreeNew, "--worktree", dir, "--offline", "--state", filepath.Join(dir, "no-state"))
	if code != 0 || !strings.Contains(out, "nothing to do") || errOut != "" {
		t.Fatalf("set: %d, %s, %s", code, out, errOut)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) || e2eRead(t, path) != doc {
		t.Fatal("no-op rewrote the file")
	}
}

func TestWorktreeOnlyAgent(t *testing.T) {
	other := worktreeModelDoc(worktreeOld)
	dir := worktreeFixture(t, map[string]string{
		"agents/alpha.md":   worktreeModelDoc(worktreeOld),
		"agents/beta.md":    other,
		"skills/x/SKILL.md": "`alpha` uses Hy4\n`alpha` and `beta` use Hy4\n`beta` uses Hy4\nHy4\n",
	})
	code, out, errOut := e2eRun(t, "models", "set", "--only-agent", "--worktree", dir,
		"--state", filepath.Join(dir, "no-state"), "--offline", "alpha", worktreeNew)
	if code != 0 || !strings.Contains(out, "review: skills/x/SKILL.md:2  Hy4") {
		t.Fatalf("set: %d, %s, %s", code, out, errOut)
	}
	if got := e2eRead(t, filepath.Join(dir, "skills/x/SKILL.md")); got != "`alpha` uses "+worktreeNew+"\n`alpha` and `beta` use Hy4\n`beta` uses Hy4\nHy4\n" {
		t.Fatalf("skill = %q", got)
	}
	if got := e2eRead(t, filepath.Join(dir, "agents/beta.md")); got != other {
		t.Fatalf("other agent = %q", got)
	}
	if got := e2eRead(t, filepath.Join(dir, "agents/alpha.md")); got != worktreeModelDoc(worktreeNew) {
		t.Fatalf("selected agent = %q", got)
	}
}

func TestWorktreeModelSetValidation(t *testing.T) {
	for _, tc := range []struct{ name, alpha, beta, errorText string }{
		{"missing", "# no key\n", "", "has no current model"},
		{"invalid-other-frontmatter", worktreeModelDoc(worktreeOld), "---\nmodel: " + worktreeOld + "\nmodel: duplicate\n---\n", "duplicate model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := worktreeFixture(t, map[string]string{"agents/alpha.md": tc.alpha, "agents/beta.md": tc.beta})
			code, _, errOut := e2eRun(t, "models", "set", "--worktree", dir, "--state", filepath.Join(dir, "no-state"), "--offline", "alpha", worktreeNew)
			if code != 2 || !strings.Contains(errOut, tc.errorText) {
				t.Fatalf("set: %d, %s", code, errOut)
			}
			for name, want := range map[string]string{"alpha": tc.alpha, "beta": tc.beta} {
				if got := e2eRead(t, filepath.Join(dir, "agents", name+".md")); got != want {
					t.Fatalf("validation changed %s: %q", name, got)
				}
			}
		})
	}
}

func TestWorktreeModelSetPrecedence(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"explicit-target", "would set model"},
		{"recorded-repo", "would update 1 reference"},
		{"cwd", "would update 2 reference"},
		{"legacy-fallback", "would set model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := worktreeFixture(t, map[string]string{
				"local/agents/alpha.md":  worktreeModelDoc(worktreeOld),
				"cwd/agents/alpha.md":    worktreeModelDoc(worktreeOld) + "`Hy4`\n",
				"target/agents/alpha.md": "# installed\n",
			})
			repo, cwd, target := filepath.Join(root, "local"), filepath.Join(root, "cwd"), filepath.Join(root, "target")
			t.Chdir(cwd)
			if tc.name != "legacy-fallback" {
				e2eWrite(t, filepath.Join(cwd, "go.mod"), "module agent-sync\n")
			}
			if tc.name == "cwd" || tc.name == "legacy-fallback" {
				repo = "https://example.invalid/repo"
			}
			stateDir := filepath.Join(root, "fixture-state")
			stateData := fmt.Sprintf(`{"version":%d,"repo":%q,"files":{"agents/alpha.md":{"exists":true}},"model_prefs":{"agents/alpha.md":{"mode":"explicit","model":"local/pref"}}}`, state.CurrentVersion, repo)
			if tc.name == "explicit-target" || tc.name == "legacy-fallback" {
				stateData = fmt.Sprintf(`{"version":%d,"repo":%q,"files":{"agents/alpha.md":{"exists":true}}}`, state.CurrentVersion, repo)
			}
			e2eWrite(t, state.Path(stateDir), stateData)
			t.Setenv("HOME", root)
			if tc.name == "legacy-fallback" {
				e2eWrite(t, filepath.Join(defaultTarget(), "agents/alpha.md"), "# installed\n")
			}
			args := []string{"models", "set", "--offline", "--dry-run", "alpha", worktreeNew, "--state", stateDir}
			if tc.name == "explicit-target" {
				args = append(args, "--target", target)
			}
			code, out, errOut := e2eRun(t, args...)
			if code != 0 || !strings.Contains(out, tc.want) {
				t.Fatalf("set: %d, %s, %s", code, out, errOut)
			}
			if tc.name == "legacy-fallback" && !strings.Contains(errOut, "no worktree detected") {
				t.Errorf("missing legacy fallback note: %s", errOut)
			}
			if tc.name == "recorded-repo" || tc.name == "cwd" {
				if !strings.Contains(errOut, "warning: agents/alpha.md has stored pref local/pref; run 'models reset agents/alpha.md' after commit+pull") {
					t.Errorf("missing stale preference warning: %s", errOut)
				}
			} else if code, _, errOut := e2eRun(t, append(args, "--only-agent")...); code != 2 || !strings.Contains(errOut, "requires a worktree") {
				t.Errorf("only-agent without a worktree: %d, %s", code, errOut)
			}
			if got := e2eRead(t, state.Path(stateDir)); got != stateData {
				t.Errorf("state changed: %s", got)
			}
			if _, err := os.Stat(filepath.Join(stateDir, "state.lock")); !os.IsNotExist(err) {
				t.Errorf("unexpected state lock: %v", err)
			}
		})
	}
}

func TestWorktreeCatalogModelAlias(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		fmt.Fprint(w, `{"vendor":{"id":"vendor","name":"Vendor","models":{"old":{"id":"old","name":"Unique Display Name"},"new":{"id":"new","name":"Different Model"}}}}`)
	}))
	t.Cleanup(srv.Close)
	dir := worktreeFixture(t, map[string]string{"agents/alpha.md": worktreeModelDoc("vendor/old"), "AGENTS.md": "`Unique Display Name`; `Different Model`; `Unique Display Name` `#high`\n"})
	code, out, errOut := e2eRun(t, "models", "set", "alpha", "vendor/new", "--catalog", srv.URL,
		"--worktree", dir, "--state", filepath.Join(dir, "no-state"), "--dry-run")
	if code != 0 || requests.Load() != 1 || !strings.Contains(out, "AGENTS.md:1  Unique Display Name -> vendor/new") ||
		strings.Contains(out, "Different Model") || !strings.Contains(out, "(split variant)") {
		t.Fatalf("set: %d, requests=%d, %s, %s", code, requests.Load(), out, errOut)
	}
}

func TestWorktreeSplitVariantMatchingAlias(t *testing.T) {
	const oldRef = "claude-agent/opus#high"
	const newRef = "claude-agent/opus#medium"
	prose := "`architect` on Opus `#high`\r\n" +
		"`sonnet` on Sonnet `#medium`\r\n" +
		"Sibling openai/gpt-6-luna#medium stays\r\n"
	dir := worktreeFixture(t, map[string]string{
		"agents/alpha.md":   worktreeModelDoc(oldRef),
		"skills/x/SKILL.md": prose,
	})
	args := []string{"models", "set", "alpha", newRef, "--worktree", dir, "--offline", "--state", filepath.Join(dir, "no-state")}
	code, out, errOut := e2eRun(t, append(args, "--dry-run")...)
	if code != 0 || errOut != "" || !strings.Contains(out, "skills/x/SKILL.md:1  Opus `#high` -> "+newRef) {
		t.Fatalf("dry-run: %d, %s, %s", code, out, errOut)
	}
	if code, _, errOut := e2eRun(t, args...); code != 0 || errOut != "" {
		t.Fatalf("set: %d, %s", code, errOut)
	}
	want := "`architect` on " + newRef + "\r\n`sonnet` on Sonnet `#medium`\r\nSibling openai/gpt-6-luna#medium stays\r\n"
	got := e2eRead(t, filepath.Join(dir, "skills/x/SKILL.md"))
	if got != want {
		t.Fatalf("skill = %q, want %q", got, want)
	}
	if strings.Contains(got, "`#high`") {
		t.Fatalf("orphan split variant left behind: %q", got)
	}
}

func TestWorktreeSplitVariantOtherVariantReported(t *testing.T) {
	const oldRef = "claude-agent/opus#high"
	prose := "`architect` on Opus `#low`\nSonnet `#medium`\n"
	dir := worktreeFixture(t, map[string]string{
		"agents/alpha.md":   worktreeModelDoc(oldRef),
		"skills/x/SKILL.md": prose,
	})
	code, out, errOut := e2eRun(t, "models", "set", "alpha", "claude-agent/opus#medium",
		"--worktree", dir, "--offline", "--state", filepath.Join(dir, "no-state"))
	if code != 0 || errOut != "" || !strings.Contains(out, "review: skills/x/SKILL.md:1  Opus (split variant)") {
		t.Fatalf("set: %d, %s, %s", code, out, errOut)
	}
	if got := e2eRead(t, filepath.Join(dir, "skills/x/SKILL.md")); got != prose {
		t.Fatalf("skill = %q, want %q", got, prose)
	}
}

func TestWorktreeSplitVariantFormattedNotRewritten(t *testing.T) {
	const oldRef = "claude-agent/opus#high"
	prose := "`architect` on Opus (`#high`)\r\n" +
		"**Opus** `#high`\r\n" +
		"Sibling Sonnet `#medium`\r\n"
	dir := worktreeFixture(t, map[string]string{
		"agents/alpha.md":   worktreeModelDoc(oldRef),
		"skills/x/SKILL.md": prose,
	})
	code, out, errOut := e2eRun(t, "models", "set", "alpha", "claude-agent/opus#medium",
		"--worktree", dir, "--offline", "--state", filepath.Join(dir, "no-state"))
	if code != 0 || errOut != "" ||
		!strings.Contains(out, "review: skills/x/SKILL.md:1  Opus (split variant)") ||
		!strings.Contains(out, "review: skills/x/SKILL.md:2  Opus (split variant)") {
		t.Fatalf("set: %d, %s, %s", code, out, errOut)
	}
	if got := e2eRead(t, filepath.Join(dir, "skills/x/SKILL.md")); got != prose {
		t.Fatalf("skill = %q, want byte-identical %q", got, prose)
	}
}

// readmeScopeFixture mirrors the real README table (one canonical ref per row)
// plus a Spanish historical line that must be reported, never rewritten.
func readmeScopeFixture(t *testing.T) (string, string) {
	t.Helper()
	const readme = "| `orchestrator` | `" + worktreeOld + "` | Coordinación. |\r\n" +
		"El mayor consumidor es Hy4, antes GLM-5.3.\r\n" +
		"| `other` | `" + worktreeOld + "` | Otro. |\r\n" +
		"| `sibling` | `opencode-go/hy4#low` | No cambia. |\r\n"
	dir := worktreeFixture(t, map[string]string{
		"agents/orchestrator.md": worktreeModelDoc(worktreeOld),
		"agents/other.md":        worktreeModelDoc(worktreeOld),
		"README.md":              readme,
	})
	return dir, readme
}

func TestWorktreeReadmeModelScope(t *testing.T) {
	dir, readme := readmeScopeFixture(t)
	args := []string{"models", "set", "orchestrator", worktreeNew, "--worktree", dir, "--offline", "--state", filepath.Join(dir, "no-state")}
	code, out, errOut := e2eRun(t, append(args, "--dry-run")...)
	if code != 0 || errOut != "" {
		t.Fatalf("dry-run: %d, %s, %s", code, out, errOut)
	}
	for _, want := range []string{
		"README.md:1  " + worktreeOld + " -> " + worktreeNew,
		"README.md:3  " + worktreeOld + " -> " + worktreeNew,
		"review: README.md:2  Hy4 (migration/history line)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run missing %q:\n%s", want, out)
		}
	}
	if got := e2eRead(t, filepath.Join(dir, "README.md")); got != readme {
		t.Fatalf("dry-run changed README.md: %q", got)
	}
	if code, _, errOut := e2eRun(t, args...); code != 0 || errOut != "" {
		t.Fatalf("set: %d, %s", code, errOut)
	}
	want := "| `orchestrator` | `" + worktreeNew + "` | Coordinación. |\r\n" +
		"El mayor consumidor es Hy4, antes GLM-5.3.\r\n" +
		"| `other` | `" + worktreeNew + "` | Otro. |\r\n" +
		"| `sibling` | `opencode-go/hy4#low` | No cambia. |\r\n"
	if got := e2eRead(t, filepath.Join(dir, "README.md")); got != want {
		t.Fatalf("README.md = %q, want %q", got, want)
	}
}

func TestWorktreeReadmeOnlyAgent(t *testing.T) {
	dir, readme := readmeScopeFixture(t)
	args := []string{"models", "set", "orchestrator", worktreeNew, "--only-agent", "--worktree", dir, "--offline", "--state", filepath.Join(dir, "no-state")}
	code, out, errOut := e2eRun(t, append(args, "--dry-run")...)
	if code != 0 || errOut != "" {
		t.Fatalf("dry-run: %d, %s, %s", code, out, errOut)
	}
	for _, want := range []string{
		"README.md:1  " + worktreeOld + " -> " + worktreeNew,
		"review: README.md:2  Hy4 (migration/history line)",
		"review: README.md:3  " + worktreeOld + " (not a single-agent reference)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run missing %q:\n%s", want, out)
		}
	}
	if got := e2eRead(t, filepath.Join(dir, "README.md")); got != readme {
		t.Fatalf("dry-run changed README.md: %q", got)
	}
	if code, _, errOut := e2eRun(t, args...); code != 0 || errOut != "" {
		t.Fatalf("set: %d, %s", code, errOut)
	}
	want := "| `orchestrator` | `" + worktreeNew + "` | Coordinación. |\r\n" +
		"El mayor consumidor es Hy4, antes GLM-5.3.\r\n" +
		"| `other` | `" + worktreeOld + "` | Otro. |\r\n" +
		"| `sibling` | `opencode-go/hy4#low` | No cambia. |\r\n"
	if got := e2eRead(t, filepath.Join(dir, "README.md")); got != want {
		t.Fatalf("README.md = %q, want %q", got, want)
	}
}
