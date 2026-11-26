package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"agent-sync/internal/catalog"
	"agent-sync/internal/manifest"
	"agent-sync/internal/modelpref"
	"agent-sync/internal/pathsafe"
	"agent-sync/internal/state"
	"agent-sync/internal/targetfs"
)

// modelSetFlagOrder allows flags after the two operands without changing flag
// parsing for other commands. Keep attached values and honor the -- separator.
func modelSetFlagOrder(fs *flag.FlagSet, args []string) []string {
	var flags, operands []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			operands = append(operands, args[i+1:]...)
			break
		}
		if len(a) < 2 || a[0] != '-' {
			operands = append(operands, a)
			continue
		}
		flags = append(flags, a)
		name, _, attached := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-"), "=")
		if f := fs.Lookup(name); f != nil && !attached {
			b, boolean := f.Value.(interface{ IsBoolFlag() bool })
			if !boolean || !b.IsBoolFlag() {
				if i+1 == len(args) {
					return flags // Let flag.Parse report the missing argument.
				}
				i++
				flags = append(flags, args[i])
			}
		}
	}
	return append(append(flags, "--"), operands...)
}

// Read state only for discovery and warning metadata, never for ownership or
// journal checks; the worktree path neither locks nor writes state.
func detectModelWorktree(explicit, stateDir string) (string, *state.State, error) {
	if stateDir == "" {
		stateDir = defaultState()
	}
	st, exists, err := state.Load(stateDir)
	if explicit != "" {
		return explicit, st, err
	}
	if exists && st.Repo != "" && !isRemoteRepo(st.Repo) && isModelDirectory(st.Repo) {
		return st.Repo, st, nil
	}
	cwd, cwdErr := os.Getwd()
	if cwdErr == nil && isModelDirectory(filepath.Join(cwd, "agents")) {
		data, readErr := os.ReadFile(filepath.Join(cwd, "go.mod"))
		if readErr == nil && agentSyncModule.Match(data) {
			return cwd, st, err
		}
	}
	return "", st, err
}

var agentSyncModule = regexp.MustCompile(`(?m)^[\t ]*module[\t ]+(?:agent-sync|"agent-sync")[\t ]*(?://[^\r\n]*)?\r?$`)

func isModelDirectory(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

func runWorktreeModelSet(ctx context.Context, dir, agentArg, newRef string, onlyAgent, dryRun bool, catalogURL string, offline bool, st *state.State, stateErr error, stdout, stderr io.Writer) int {
	rel, err := resolveAgentPath(agentArg, manifest.Agents())
	if err == nil {
		err = modelpref.ValidateRef(newRef)
	}
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	c, err := verifyModelCatalog(ctx, catalogURL, offline, newRef, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	if stateErr != nil {
		fmt.Fprintf(stderr, "warning: could not check stored model preferences: %v\n", stateErr)
	}
	return syncWorktree(dir, rel, newRef, onlyAgent, dryRun, c, st, stdout, stderr)
}

var knownModelAliases = map[string][]string{
	"opencode-go/hy4":                 {"Hy4"},
	"opencode-go/glm-5.3":             {"GLM-5.3"},
	"claude-agent/sonnet":             {"Sonnet"},
	"claude-agent/opus":               {"Opus"},
	"openai/gpt-6.2-sol":              {"GPT-6.2 Sol"},
	"openai/gpt-6-luna":               {"GPT-6 Luna"},
	"opencode-go/deepseek-v4.1-flash": {"DeepSeek V4.1 Flash"},
}

type modelSearch struct {
	text    string
	review  string
	display bool
}

func modelSearches(old string, c *catalog.Catalog) []modelSearch {
	provider, model, variant, _ := modelpref.ParseRef(old)
	base := provider + "/" + model
	aliases := knownModelAliases[base]
	if c != nil {
		if _, m, ok := c.Lookup(old); ok && m.Name != "" {
			aliases = append(aliases[:len(aliases):len(aliases)], m.Name)
		}
	}
	searches := []modelSearch{{text: old}, {text: model, review: "bare ref"}}
	if variant != "" {
		searches = append(searches, modelSearch{text: base, review: "missing variant"},
			modelSearch{text: model + "#" + variant, review: "bare ref"})
	}
	for _, alias := range aliases {
		if variant != "" {
			searches = append(searches, modelSearch{text: alias + "#" + variant, display: true})
		}
		searches = append(searches, modelSearch{text: alias, display: true})
	}
	return searches
}

var (
	modelHistory = regexp.MustCompile(`(?i)→|->|\bchanged[ \t]+from\b|\bpreviously\b|\bmigrat|\bantes\b|\bpreviamente\b|\banterior(?:mente)?\b`)
	splitVariant = regexp.MustCompile("^[`*_]*[ \\t]+(?:[(`*_]*[ \\t]*)#[A-Za-z0-9_-]+")
	// splitVariantRewrite is deliberately stricter than splitVariant: only a
	// plain whitespace separator (plus optional balanced backticks) is safe to
	// consume whole, so surrounding formatting like parentheses or bold markers
	// is never eaten and left unbalanced.
	splitVariantRewrite = regexp.MustCompile("^[ \t]+`?#([A-Za-z0-9_-]+)`?")
	versionSuffix       = regexp.MustCompile(`^[ \t]+[0-9]`)
)

type worktreeHit struct {
	modelpref.Occ
	review string
}

func worktreeHits(raw []byte, searches []modelSearch, variant string) []worktreeHit {
	var hits []worktreeHit
	for _, s := range searches {
		for _, occ := range modelpref.FindRefs(raw, s.text) {
			tail := raw[occ.Offset+occ.Length:]
			review := s.review
			if s.display && versionSuffix.Match(tail) {
				review = "version suffix"
			}
			// A display-name alias followed by the old model's own variant
			// written as a split variant ("Opus `#high`") is rewritten as one
			// span, so the variant is consumed instead of left orphaned. Only
			// a plain separator qualifies; otherwise the hit stays reported.
			if s.display && review == "" && variant != "" {
				if m := splitVariantRewrite.FindStringSubmatchIndex(string(tail)); m != nil &&
					strings.EqualFold(string(tail[m[2]:m[3]]), variant) {
					occ.Length += m[1]
				}
			}
			hits = append(hits, worktreeHit{occ, review})
		}
	}
	// For coincident hits, retain the longest match (e.g. a display name
	// containing the bare ID). For duplicates, retain the first decision.
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Offset == hits[j].Offset {
			return hits[i].Length > hits[j].Length
		}
		return hits[i].Offset < hits[j].Offset
	})
	out := hits[:0]
	end := 0
	for _, hit := range hits {
		if hit.Offset >= end {
			out = append(out, hit)
			end = hit.Offset + hit.Length
		}
	}
	return out
}

func mentionsOnlyAgent(line []byte, selected string, agents []string) bool {
	mentioned := false
	for _, rel := range agents {
		name := filepath.Base(rel)
		if len(modelpref.FindRefs(line, rel)) == 0 &&
			len(modelpref.FindRefs(line, name)) == 0 &&
			len(modelpref.FindRefs(line, strings.TrimSuffix(name, ".md"))) == 0 {
			continue
		}
		if rel != selected {
			return false
		}
		mentioned = true
	}
	return mentioned
}

func modelHitReview(hit worktreeHit, line []byte, tail []byte) string {
	switch {
	case modelHistory.Match(line):
		return "migration/history line"
	case splitVariant.Match(tail):
		return "split variant"
	default:
		return hit.review
	}
}

type worktreeEdit struct {
	rel    string
	before []byte
	after  []byte
}

func planModelFile(raw []byte, file, selected, newRef string, searches []modelSearch, variant string, onlyAgent bool, agents []string) ([]byte, []worktreeHit, error) {
	hits := worktreeHits(raw, searches, variant)
	lines := bytes.Split(raw, []byte{'\n'})
	var replacements []modelpref.Occ
	var model modelpref.Occ
	var hasModel, checkedModel, editModel bool
	for i := range hits {
		hit := &hits[i]
		line := lines[hit.Line-1]
		tail, _, _ := bytes.Cut(raw[hit.Offset+hit.Length:], []byte{'\n'})
		hit.review = modelHitReview(*hit, line, tail)
		if hit.review != "" {
			continue
		}
		if onlyAgent && ((!hit.InFrontmatter && !mentionsOnlyAgent(line, selected, agents)) ||
			(hit.InFrontmatter && file != selected)) {
			hit.review = "not a single-agent reference"
			continue
		}
		if hit.InFrontmatter {
			if !checkedModel {
				var err error
				model, hasModel, err = modelpref.ModelOccurrence(raw)
				if err != nil {
					return nil, nil, err
				}
				checkedModel = true
			}
			switch {
			case hasModel && hit.Occ == model:
				editModel = true
				continue
			case hasModel && hit.Offset >= model.Offset && hit.Offset < model.Offset+model.Length:
				hit.review = "not the entire model scalar"
				continue
			case onlyAgent:
				hit.review = "outside the model field"
				continue
			}
		}
		replacements = append(replacements, hit.Occ)
	}
	if editModel {
		// Validate/render the model change before writing. Use just the
		// rendered value for the splice, keeping any original scalar quotes
		// and leaving other occurrences on the same line independently editable.
		rendered, _, err := modelpref.Render(raw, modelpref.Pref{Mode: modelpref.ModeExplicit, Model: newRef})
		if err != nil {
			return nil, nil, err
		}
		value, ok, err := modelpref.ModelOf(rendered)
		if err != nil || !ok || value != newRef {
			return nil, nil, fmt.Errorf("cannot render model reference %q in frontmatter", newRef)
		}
		replacements = append(replacements, model)
		sort.Slice(replacements, func(i, j int) bool { return replacements[i].Offset < replacements[j].Offset })
	}
	out := modelpref.ReplaceRefs(raw, replacements, newRef)
	if checkedModel && len(replacements) != 0 {
		value, ok, err := modelpref.ModelOf(out)
		if err != nil || (editModel && (!ok || value != newRef)) {
			return nil, nil, fmt.Errorf("replacement would invalidate the model field")
		}
	}
	return out, hits, nil
}

func syncWorktree(dir, rel, newRef string, onlyAgent, dryRun bool, c *catalog.Catalog, st *state.State, stdout, stderr io.Writer) int {
	if err := pathsafe.CheckNoSymlinkParents(dir); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	exists, raw, err := targetfs.Read(dir, rel)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	old, has, err := modelpref.ModelOf(raw)
	switch {
	case err != nil:
		fmt.Fprintf(stderr, "error: %s: %v\n", rel, err)
		return 2
	case !exists || !has || old == "":
		fmt.Fprintf(stderr, "error: %s has no current model in the worktree\n", rel)
		return 2
	case old == newRef:
		fmt.Fprintf(stdout, "%s already uses %s; nothing to do\n", rel, newRef)
		return 0
	}
	if err := modelpref.ValidateRef(old); err != nil {
		fmt.Fprintf(stderr, "error: %s: invalid current model: %v\n", rel, err)
		return 2
	}
	files, err := targetfs.List(dir, manifest.ModelScope())
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	var agents []string
	for _, file := range files {
		if manifest.Agents().Match(file) {
			agents = append(agents, file)
		}
	}
	_, _, variant, _ := modelpref.ParseRef(old)
	searches := modelSearches(old, c)
	var edits []worktreeEdit
	var report strings.Builder
	var changed, skipped int
	for _, file := range files {
		exists, before, err := targetfs.Read(dir, file)
		if err != nil || !exists || (file == rel && !bytes.Equal(raw, before)) {
			if err == nil {
				err = fmt.Errorf("%s changed while scanning the worktree", file)
			}
			fmt.Fprintln(stderr, "error:", err)
			return 1
		}
		after, hits, err := planModelFile(before, file, rel, newRef, searches, variant, onlyAgent, agents)
		if err != nil {
			fmt.Fprintf(stderr, "error: %s: %v\n", file, err)
			return 2
		}
		for _, h := range hits {
			text := before[h.Offset : h.Offset+h.Length]
			if h.review != "" {
				fmt.Fprintf(&report, "review: %s:%d  %s (%s)\n", file, h.Line, text, h.review)
				skipped++
			} else {
				if dryRun {
					fmt.Fprintf(&report, "%s:%d  %s -> %s\n", file, h.Line, text, newRef)
				}
				changed++
			}
		}
		if !bytes.Equal(before, after) {
			edits = append(edits, worktreeEdit{file, before, after})
		}
	}
	if !dryRun {
		// Check the complete plan before the first write, so an intervening
		// edit detected during the scan is not overwritten.
		for _, e := range edits {
			exists, current, err := targetfs.Read(dir, e.rel)
			if err != nil || !exists || !bytes.Equal(current, e.before) {
				if err == nil {
					err = fmt.Errorf("%s changed since the worktree was scanned", e.rel)
				}
				fmt.Fprintln(stderr, "error:", err)
				return 1
			}
		}
		for i, e := range edits {
			if err := targetfs.WriteAtomic(dir, e.rel, e.after); err != nil {
				fmt.Fprintf(stderr, "error: %s: %v\n", e.rel, err)
				if i > 0 {
					fmt.Fprintln(stderr, "already written:")
					for _, written := range edits[:i] {
						fmt.Fprintln(stderr, " ", written.rel)
					}
				}
				return 1
			}
		}
	}
	for _, e := range edits {
		if st == nil || !manifest.Agents().Match(e.rel) {
			continue
		}
		if pref, ok := st.ModelPrefs[e.rel]; ok {
			value := pref.Model
			if value == "" {
				value = string(pref.Mode)
			}
			fmt.Fprintf(stderr, "warning: %s has stored pref %s; run 'models reset %s' after commit+pull\n", e.rel, value, e.rel)
		}
	}
	fmt.Fprint(stdout, report.String())
	verb := "updated"
	if dryRun {
		verb = "dry-run: would update"
	}
	fmt.Fprintf(stdout, "%s %d reference(s) in %d file(s); %d for review\n", verb, changed, len(edits), skipped)
	return 0
}
