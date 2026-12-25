package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/axnic/rtunk/pkg/trunk/output"
)

// TestCheckRunCmd_UnsupportedFormatFails: a linter rtunk cannot run fails the check instead of
// passing for a clean one, while a formatter-only linter is no business of check -- both without ever attempting a network fetch or a real tool
// invocation -- neither linter here references any Tools, so there is nothing to download.
func TestCheckRunCmd_UnsupportedFormatFails(t *testing.T) {
	cfgPath, repoRoot := writeLinterFixture(t, []string{"unsupported-fmt", "formatter-only"}, `    - name: unsupported-fmt
      description: Uses a made-up Output value this project will never implement
      files: [ALL]
      commands:
        - name: lint
          run: echo unused
          output: xml
    - name: formatter-only
      description: Only has a Formatter command, never run by check at all
      files: [ALL]
      commands:
        - name: fmt
          run: echo unused
          output: rewrite
          formatter: true
          in_place: true
`)
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "app.txt"), []byte("content\n"), 0o644))

	cacheDir := t.TempDir()
	stdout, stderr, err := run2(t, "--config", cfgPath, "--cache-dir", cacheDir, "check", filepath.Dir(filepath.Dir(cfgPath)))
	require.EqualError(t, err, "check: a linter failed to run")
	assert.Contains(t, stdout, "✖ unsupported-fmt  failed to run")
	assert.Contains(t, stdout, "rtunk cannot run this linter: unsupported output format \"xml\"\n")
	assert.Contains(t, stdout, "✖ no issues · 1 failure\n")
	assert.NotContains(t, stderr, "formatter-only", "formatter-only produces no event at all")
}

// TestCheckRunCmd_SecurityOnly: --security-only keeps commands tagged is_security: true and
// drops every other command entirely -- "secure" always reports a finding (pass_fail, exit 1,
// is_security: true), "plain" always reports one too (pass_fail, exit 1, no is_security tag).
func TestCheckRunCmd_SecurityOnly(t *testing.T) {
	cfgPath, repoRoot := writeLinterFixture(t, []string{"secure", "plain"}, `    - name: secure
      description: Security linter
      files: [ALL]
      commands:
        - name: check
          run: "false"
          output: pass_fail
          is_security: true
    - name: plain
      description: Non-security linter
      files: [ALL]
      commands:
        - name: check
          run: "false"
          output: pass_fail
`)
	require.NoError(t, os.MkdirAll(filepath.Join(repoRoot, "work"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "work", "file.txt"), []byte("hi\n"), 0o644))

	cacheDir := t.TempDir()
	stdout, _, err := run2(t, "--config", cfgPath, "--cache-dir", cacheDir, "check", filepath.Join(repoRoot, "work"))
	require.Error(t, err)
	assert.Contains(t, stdout, "work/file.txt  (2)\n", "without --security-only, both linters report")

	stdout, _, err = run2(t, "--config", cfgPath, "--cache-dir", cacheDir, "check", filepath.Join(repoRoot, "work"), "--security-only")
	require.Error(t, err)
	assert.Contains(t, stdout, "work/file.txt  (1)\n  0:0  high    file did not pass  secure [security]\n")
	assert.NotContains(t, stdout, "plain", "--security-only must drop the non-security linter entirely")
}

// writeLinterFixture builds a trunk.yaml + local plugin source under t.TempDir(), laid out the
// way findConfig/checkRunCmd expect a real repo (<repoRoot>/.trunk/trunk.yaml, repoRoot two
// directories up): enabled lists the linter ids to turn on, and lintYAML is the raw `lint:
// definitions:` block content (everything checkRunCmd/lintersListCmd need -- names, descriptions,
// files, commands). Returns the trunk.yaml path and repoRoot.
func writeLinterFixture(t *testing.T, enabled []string, lintYAML string) (cfgPath, repoRoot string) {
	t.Helper()
	repoRoot = t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(repoRoot, ".trunk"), 0o755))
	// parseSourceDir only treats linters/<name>/plugin.yaml (a subdirectory) as a resource file
	// contributing lint.definitions[] -- linters/plugin.yaml itself is the category-root file
	// (comment_formats/files only), same layout the real pluginrepo fixture uses.
	require.NoError(t, os.MkdirAll(filepath.Join(repoRoot, "pluginrepo", "linters", "fixture"), 0o755))

	enabledYAML := ""
	for _, e := range enabled {
		enabledYAML += "    - " + e + "\n"
	}
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, ".trunk", "trunk.yaml"), []byte(`version: "0.1"
plugins:
  sources:
    - id: local
      local: pluginrepo
lint:
  enabled:
`+enabledYAML), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "pluginrepo", "linters", "fixture", "plugin.yaml"),
		[]byte("lint:\n  definitions:\n"+lintYAML), 0o644))
	return filepath.Join(repoRoot, ".trunk", "trunk.yaml"), repoRoot
}

// TestCheckRunCmd_FailedLinterKeepsOtherFindings covers item 4: a Failed event used to return
// immediately from inside the events loop, discarding every Finding already collected from other
// linters in the same run and skipping the report entirely. "alpha" always reports a finding
// (pass_fail, exit 1, no error_codes); "beta" always crashes (exit 1, error_codes: [1]) --
// cfg.Lint.Definitions is a Go map, so whichever event Run() happens to send first, alpha's
// finding must still reach the printed report, and the command must still return a non-nil error.
func TestCheckRunCmd_FailedLinterKeepsOtherFindings(t *testing.T) {
	cfgPath, repoRoot := writeLinterFixture(t, []string{"alpha", "beta"}, `    - name: alpha
      description: Alpha linter
      files: [ALL]
      commands:
        - name: check
          run: "false"
          output: pass_fail
    - name: beta
      description: Beta linter
      files: [ALL]
      commands:
        - name: check
          run: "false"
          output: pass_fail
          error_codes: [1]
`)
	require.NoError(t, os.MkdirAll(filepath.Join(repoRoot, "work"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "work", "file.txt"), []byte("hi\n"), 0o644))

	cacheDir := t.TempDir()
	stdout, stderr, err := run2(t, "--config", cfgPath, "--cache-dir", cacheDir, "check", filepath.Join(repoRoot, "work"))
	require.Error(t, err)
	assert.EqualError(t, err, "check: a linter failed to run")

	assert.Contains(t, stdout, "  (1)\n", "alpha's finding must still be printed despite beta's Failed event")
	assert.Contains(t, stdout, "work/file.txt  (1)\n  0:0  high    file did not pass  alpha\n")
	assert.Contains(t, stdout, "FAILURES\n  ✖ beta  failed to run  rtunk logs show ")

	// cfg.Lint.Definitions is a Go map, so alpha/beta's lines can interleave in either order;
	// one progress line per finished linter (no running lines).
	lines := strings.Split(strings.TrimRight(stderr, "\n"), "\n")
	require.Len(t, lines, 2, "stderr: %s", stderr)
	assert.Contains(t, stderr, "alpha")
	assert.Contains(t, stderr, "done     1 issue")
	assert.Contains(t, stderr, "failed   engine: beta: check exited 1: ")
}

// TestCheckRunCmd_DedupesUnsupportedByLinter: "multiskip" has 3 commands, each unsupported for a
// different reason; the report counts one failed linter, with its first command's reason.
func TestCheckRunCmd_DedupesUnsupportedByLinter(t *testing.T) {
	cfgPath, repoRoot := writeLinterFixture(t, []string{"multiskip"}, `    - name: multiskip
      description: Multi skip linter
      files: [ALL]
      commands:
        - name: c1
          run: "faketool sarif ${target} ${workspace}"
          output: sarif
        - name: c2
          run: "faketool sarif ${target}"
          output: xml
        - name: c3
          run: "faketool sarif ${target}"
          output: sarif
          parser:
            runtime: python
            run: convert.py
`)
	require.NoError(t, os.MkdirAll(filepath.Join(repoRoot, "work"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "work", "file.txt"), []byte("hi\n"), 0o644))

	cacheDir := t.TempDir()
	stdout, stderr, err := run2(t, "--config", cfgPath, "--cache-dir", cacheDir, "check", filepath.Join(repoRoot, "work"))
	require.Error(t, err, "stderr: %s", stderr)

	assert.Contains(t, stdout, "unsupported template var \"${workspace}\"\n")
	assert.Contains(t, stdout, "· 1 failure\n")
}

// TestCheckRunCmd_DoesNotRunInPlaceCommands proves the read-only contract: check must never
// execute a command with InPlace: true, even one that (unusually, but reachable via a real
// catalog example -- sourcery's own real "fix" command) sets InPlace without Formatter. Before
// this fix, check's own predicate (!cmd.Formatter) let such a command straight through, since
// only Formatter was excluded -- confirmed via real reproduction that check would silently
// rewrite the target file and report a clean "0 issue(s)".
func TestCheckRunCmd_DoesNotRunInPlaceCommands(t *testing.T) {
	cfgPath, repoRoot := writeLinterFixture(t, []string{"sneaky"}, `    - name: sneaky
      description: An in_place command with no formatter marker (real catalog shape -- sourcery's own "fix" command)
      files: [ALL]
      commands:
        - name: fix
          run: printf 'REWRITTEN\n' > ${target}
          output: rewrite
          success_codes: [0]
          in_place: true
`)
	require.NoError(t, os.MkdirAll(filepath.Join(repoRoot, "work"), 0o755))
	target := filepath.Join(repoRoot, "work", "file.txt")
	require.NoError(t, os.WriteFile(target, []byte("original\n"), 0o644))

	cacheDir := t.TempDir()
	stdout, stderr, err := run2(t, "--config", cfgPath, "--cache-dir", cacheDir, "check", filepath.Join(repoRoot, "work"))
	require.NoError(t, err, "stderr: %s", stderr)
	assert.Regexp(t, `^Checked 0 files with 0 linters in \d+\.\ds\n✔ no issues\n$`, stdout)
	assert.Empty(t, stderr, "an in_place command excluded from both predicates must produce no event at all")

	data, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "original\n", string(data), "check must never execute an in_place command, even one without formatter: true")
}

// TestCheckRunCmd_Fix_AppliesFixesBeforeReporting proves the two-pass ordering for real: a linter
// with both a checking command (fails while the file's content isn't "formatted\n") and a
// formatter command (rewrites it to exactly that). Plain `check` must report the finding; `check
// --fix` must not, since the formatter pass fixes the file before the checking pass ever reads it.
func TestCheckRunCmd_Fix_AppliesFixesBeforeReporting(t *testing.T) {
	cfgPath, repoRoot := writeLinterFixture(t, []string{"fakefix"}, `    - name: fakefix
      description: A fake linter with both a checker and a formatter command
      files: [ALL]
      commands:
        - name: lint
          run: grep -qxF formatted ${target}
          output: pass_fail
        - name: format
          run: printf 'formatted\n' > ${target}
          output: rewrite
          success_codes: [0]
          in_place: true
          formatter: true
`)
	require.NoError(t, os.MkdirAll(filepath.Join(repoRoot, "work"), 0o755))
	target := filepath.Join(repoRoot, "work", "file.txt")
	require.NoError(t, os.WriteFile(target, []byte("messy\n"), 0o644))

	cacheDir := t.TempDir()

	// Without --fix: the checking command reports the file as failing.
	stdout, stderr, err := run2(t, "--config", cfgPath, "--cache-dir", cacheDir, "check", filepath.Join(repoRoot, "work"))
	require.Error(t, err, "stderr: %s", stderr)
	assert.Contains(t, stdout, "  (1)\n")

	require.NoError(t, os.WriteFile(target, []byte("messy\n"), 0o644)) // reset for the --fix run

	// With --format-before-check: the formatter pass rewrites the file before the checking pass
	// ever reads it, so the finding that showed up above must be absent here.
	stdout, stderr, err = run2(t, "--config", cfgPath, "--cache-dir", cacheDir, "check", "--format-before-check", filepath.Join(repoRoot, "work"))
	require.NoError(t, err, "stderr: %s", stderr)
	assert.Contains(t, stdout, "REFORMATTED   1 file\n")
	assert.Contains(t, stdout, "✔ no issues\n")

	data, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "formatted\n", string(data))
}

// TestCheckRunCmd_Filter_OnlyRunsAllowedLinter reuses writeLinterFixture's own zero-network-call
// pattern (echo-based commands, no Tools reference) -- --filter keep-me must mean drop-me's
// commands never run at all, not merely that drop-me's findings are suppressed after the fact.
func TestCheckRunCmd_Filter_OnlyRunsAllowedLinter(t *testing.T) {
	cfgPath, _ := writeLinterFixture(t, []string{"keep-me", "drop-me"}, `    - name: keep-me
      description: Should run
      files: [ALL]
      commands:
        - name: lint
          run: echo unused
          output: xml
    - name: drop-me
      description: Should not run
      files: [ALL]
      commands:
        - name: lint
          run: echo unused
          output: xml
`)
	_, stderr, _ := run2(t, "--config", cfgPath, "check", "--filter", "keep-me", filepath.Dir(filepath.Dir(cfgPath)))
	assert.Contains(t, stderr, "keep-me")
	assert.NotContains(t, stderr, "drop-me")
}

// TestCheckRunCmd_FilterDenyList_SkipsDeniedLinter proves the deny-list form of --filter is
// reachable through the real CLI as --filter=-id (Kong parses a bare "-id" as an unknown short
// flag, so the "=" is required, not merely idiomatic -- see the reworded help text on
// checkRunCmd.Filter).
func TestCheckRunCmd_FilterDenyList_SkipsDeniedLinter(t *testing.T) {
	cfgPath, _ := writeLinterFixture(t, []string{"keep-me", "drop-me"}, `    - name: keep-me
      description: Should run
      files: [ALL]
      commands:
        - name: lint
          run: echo unused
          output: xml
    - name: drop-me
      description: Should not run
      files: [ALL]
      commands:
        - name: lint
          run: echo unused
          output: xml
`)
	_, stderr, _ := run2(t, "--config", cfgPath, "check", "--filter=-drop-me", filepath.Dir(filepath.Dir(cfgPath)))
	assert.Contains(t, stderr, "keep-me")
	assert.NotContains(t, stderr, "drop-me")
}

func TestCheckRunCmd_Exclude_SkipsExcludedLinter(t *testing.T) {
	cfgPath, _ := writeLinterFixture(t, []string{"keep-me", "drop-me"}, `    - name: keep-me
      description: Should run
      files: [ALL]
      commands:
        - name: lint
          run: echo unused
          output: xml
    - name: drop-me
      description: Should not run
      files: [ALL]
      commands:
        - name: lint
          run: echo unused
          output: xml
`)
	_, stderr, _ := run2(t, "--config", cfgPath, "check", "--exclude", "drop-me", filepath.Dir(filepath.Dir(cfgPath)))
	assert.Contains(t, stderr, "keep-me")
	assert.NotContains(t, stderr, "drop-me")
}

func TestCheckRunCmd_ShortFixFlag_MatchesLongForm(t *testing.T) {
	cfgPath, _ := writeLinterFixture(t, nil, "")
	longOut, longStderr, longErr := run2(t, "--config", cfgPath, "check", "--fix", filepath.Dir(filepath.Dir(cfgPath)))
	shortOut, shortStderr, shortErr := run2(t, "--config", cfgPath, "check", "-y", filepath.Dir(filepath.Dir(cfgPath)))
	assert.Equal(t, longErr, shortErr)
	assert.Equal(t, longOut, shortOut)
	assert.Equal(t, longStderr, shortStderr)
}

// TestCheckRunCmd_NoFix_Accepted: check already never auto-fixes unless --fix is given, so
// --no-fix asks for check's existing default -- this is a documented no-op accepted for scripts
// that pass it defensively, not a behavior change.
func TestCheckRunCmd_NoFix_Accepted(t *testing.T) {
	cfgPath, _ := writeLinterFixture(t, nil, "")
	_, _, err := run2(t, "--config", cfgPath, "check", "-n", filepath.Dir(filepath.Dir(cfgPath)))
	require.NoError(t, err)
	_, _, err = run2(t, "--config", cfgPath, "check", "--no-fix", filepath.Dir(filepath.Dir(cfgPath)))
	require.NoError(t, err)
}

// TestCheckRunCmd_PrintFailures_Accepted: check already always prints Failed events to stderr
// unconditionally -- this is a documented no-op.
func TestCheckRunCmd_PrintFailures_Accepted(t *testing.T) {
	cfgPath, _ := writeLinterFixture(t, nil, "")
	_, _, err := run2(t, "--config", cfgPath, "check", "--print-failures", filepath.Dir(filepath.Dir(cfgPath)))
	require.NoError(t, err)
}

func TestCheckRunCmd_Filter_UnknownLinter_ReturnsUsageError(t *testing.T) {
	cfgPath, _ := writeLinterFixture(t, []string{"keep-me"}, `    - name: keep-me
      description: Should run
      files: [ALL]
      commands:
        - name: lint
          run: echo unused
          output: xml
`)
	_, _, err := run2(t, "--config", cfgPath, "check", "--filter", "nope")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"nope"`)
}

func TestCheckRunCmd_NoProgressSilencesStderr(t *testing.T) {
	cfgPath, repoRoot := writeLinterFixture(t, []string{"alpha"}, `    - name: alpha
      description: Alpha linter
      files: [ALL]
      commands:
        - name: check
          run: "false"
          output: pass_fail
          error_codes: [1]
`)
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "f.txt"), []byte("x\n"), 0o644))
	cache := t.TempDir()

	_, stderr, err := run2(t, "--config", cfgPath, "--cache-dir", cache, "check", repoRoot)
	assert.Error(t, err)
	assert.Contains(t, stderr, "alpha")

	stdout, quiet, err := run2(t, "--config", cfgPath, "--cache-dir", cache, "check", "--no-progress", repoRoot)
	assert.Error(t, err, "exit code is unchanged")
	assert.Empty(t, quiet)
	assert.Contains(t, stdout, "FAILURES\n  ✖ alpha  failed to run  rtunk logs show ")
}

func TestCheckRunCmd_DeprecatedLinter_WarnsButRuns(t *testing.T) {
	cfgPath, repoRoot := writeLinterFixture(t, []string{"oldfmt"}, `    - name: oldfmt
      description: Old formatter
      deprecated: "oldfmt is now handled by newfmt. Please delete oldfmt from your config"
      files: [ALL]
      commands:
        - name: check
          run: "true"
          output: pass_fail
`)
	_, stderr, err := run2(t, "--config", cfgPath, "check", repoRoot)
	require.NoError(t, err, "a deprecated (but modern-shaped) linter must still run")
	assert.Contains(t, stderr, "oldfmt is now handled by newfmt")
}

func TestCheckRunCmd_LegacyShapeLinter_Refused(t *testing.T) {
	cfgPath, _ := writeLinterFixture(t, []string{"oldstyle"}, `    - name: oldstyle
      description: Legacy-shaped linter
      type: rewrite
      command: [oldstyle, --fix, "${target}"]
      deprecated: "oldstyle is now handled by newstyle. Please delete oldstyle from your config"
      files: [ALL]
`)
	_, _, err := run2(t, "--config", cfgPath, "check")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "oldstyle")
}

func TestCheckRunCmd_Fix_AppliesFixCommand(t *testing.T) {
	// "check" reports a finding until the file's content is genuinely "FIXED" (not a static
	// fixture), so pass 2 -- run after "fix" -- must come back clean.
	cfgPath, repoRoot := writeLinterFixture(t, []string{"fixer"}, `    - name: fixer
      files: [ALL]
      commands:
        - name: check
          run: test "$(cat ${target})" = FIXED
          output: pass_fail
        - name: fix
          run: printf FIXED > ${target}
          output: pass_fail
          in_place: true
          success_codes: [0]
`)
	f := filepath.Join(repoRoot, "needsfix.txt")
	require.NoError(t, os.WriteFile(f, []byte("broken"), 0o644))

	stdout, stderr, err := run2(t, "--config", cfgPath, "check", "--fix", f)
	require.NoError(t, err, "stderr: %s", stderr)
	assert.Contains(t, stdout, "✔ no issues\n", "the report must reflect pass 2, not the already-fixed pass 1 finding")
	got, _ := os.ReadFile(f)
	assert.Equal(t, "FIXED", string(got), "the fix command must have run")
}

// TestCheckRunCmd_Fix_FixCommandRenderIsSilent guards against a real rendering bug: --fix's own
// internal renderer for the fix-commands pass (check_run.go's fixR, opened purely to detect a
// Failed event -- its Close summary is discarded and its stdout is io.Discard) used to inherit
// the user's real --no-progress setting, so by default it printed its own progress line
// ("<linter> done <n> file(s) changed") to stderr on top of the real report's own line for the
// same linter -- a leak of internal machinery output, and on a real terminal a second concurrent
// live view fighting the main one over the same region. fixR must always render silently: only
// the report renderer (r) may write to stderr.
func TestCheckRunCmd_Fix_FixCommandRenderIsSilent(t *testing.T) {
	cfgPath, repoRoot := writeLinterFixture(t, []string{"fixer"}, `    - name: fixer
      files: [ALL]
      commands:
        - name: check
          run: test "$(cat ${target})" = FIXED
          output: pass_fail
        - name: fix
          run: printf FIXED > ${target}
          output: pass_fail
          in_place: true
          success_codes: [0]
`)
	f := filepath.Join(repoRoot, "needsfix.txt")
	require.NoError(t, os.WriteFile(f, []byte("broken"), 0o644))

	_, stderr, err := run2(t, "--config", cfgPath, "check", "--fix", f)
	require.NoError(t, err, "stderr: %s", stderr)
	assert.Equal(t, 1, strings.Count(stderr, "fixer"),
		"fixer must appear exactly once (pass 2's own report line) -- fixR must not also print one: stderr: %q", stderr)
	assert.NotContains(t, stderr, "file changed", "fixR's own doneDetail must never reach stderr")
}

func TestCheckRunCmd_Fix_AppliesFindingLevelFix(t *testing.T) {
	// The lint command reports a finding (with an inline fix) exactly once per file, marking it
	// via a sentinel file -- so pass 2, after ApplyInlineFixes has landed, comes back clean,
	// without needing this fixture to actually re-parse eslint-shaped content.
	cfgPath, repoRoot := writeLinterFixture(t, []string{"eslintish"}, `    - name: eslintish
      files: [ALL]
      commands:
        - name: lint
          output: eslint
          success_codes: [0]
          run: |
            if [ -f ${target}.done ]; then
              echo '[]'
            else
              touch ${target}.done
              printf '[{"filePath":"%s","messages":[{"ruleId":"r","severity":2,"message":"m","line":1,"column":1,"fix":{"range":[0,4],"text":"bbbb"}}]}]' ${target}
            fi
`)
	f := filepath.Join(repoRoot, "inline.txt")
	require.NoError(t, os.WriteFile(f, []byte("aaaa"), 0o644))

	_, stderr, err := run2(t, "--config", cfgPath, "check", "--fix", f)
	require.NoError(t, err, "stderr: %s", stderr)
	got, _ := os.ReadFile(f)
	assert.Equal(t, "bbbb", string(got), "the finding-level fix must have been applied")
}

func TestCheckRunCmd_Fix_NoFindings_NoFixCommandRuns(t *testing.T) {
	cfgPath, repoRoot := writeLinterFixture(t, []string{"nevercalled"}, `    - name: nevercalled
      files: [ALL]
      commands:
        - name: check
          run: "true"
          output: pass_fail
        - name: fix
          run: sh -c 'echo -n SHOULD_NOT_RUN > ${target}'
          output: pass_fail
          in_place: true
          success_codes: [0]
`)
	f := filepath.Join(repoRoot, "clean.txt")
	require.NoError(t, os.WriteFile(f, []byte("fine"), 0o644))

	_, stderr, err := run2(t, "--config", cfgPath, "check", "--fix", f)
	require.NoError(t, err, "stderr: %s", stderr)
	got, _ := os.ReadFile(f)
	assert.Equal(t, "fine", string(got), "with no findings, the fix command must never run")
}

func TestCheckRunCmd_Fix_FailedFixCommandDoesNotAbort(t *testing.T) {
	// error_codes marks exit 1 a genuine crash (a Failed event), not a pass_fail finding -- the
	// same linter both reports the finding that makes it eligible for fixing (per-linter scoping)
	// and owns the fix command that then fails.
	cfgPath, repoRoot := writeLinterFixture(t, []string{"brokenfixer"}, `    - name: brokenfixer
      files: [ALL]
      commands:
        - name: check
          run: "false"
          output: pass_fail
        - name: fix
          run: sh -c 'exit 1'
          output: pass_fail
          error_codes: [1]
          in_place: true
`)
	f := filepath.Join(repoRoot, "a.txt")
	require.NoError(t, os.WriteFile(f, []byte("x"), 0o644))

	stdout, stderr, err := run2(t, "--config", cfgPath, "check", "--fix", f)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "brokenfixer", "the fix command's own failure must surface, not a generic message")
	assert.Contains(t, stdout, "brokenfixer", "pass 2 must still run and report the still-unfixed issue")
	_ = stderr
}

func TestCheckRunCmd_Fix_UnresolvedFinding_ReportedOnce(t *testing.T) {
	// The fix command is a no-op (doesn't actually fix anything); pass 2 must still find the
	// original issue -- reported exactly once, not once per pass (pass 1's own findings must
	// never leak into the final report alongside pass 2's).
	cfgPath, repoRoot := writeLinterFixture(t, []string{"stubborn"}, `    - name: stubborn
      files: [ALL]
      commands:
        - name: check
          run: "false"
          output: pass_fail
        - name: fix
          run: "true"
          output: pass_fail
          in_place: true
          success_codes: [0]
`)
	f := filepath.Join(repoRoot, "a.txt")
	require.NoError(t, os.WriteFile(f, []byte("x"), 0o644))

	stdout, stderr, err := run2(t, "--config", cfgPath, "check", "--fix", f)
	require.Error(t, err, "stderr: %s", stderr)
	assert.Equal(t, "rtunk: check found 1 issue(s)", err.Error())
	assert.Equal(t, 1, strings.Count(stdout, "stubborn"), "the still-unresolved finding must be reported exactly once, not once per pass")
}

func TestCheckRunCmd_Fix_NeverRunsFormatters(t *testing.T) {
	cfgPath, repoRoot := writeLinterFixture(t, []string{"fmtonly"}, `    - name: fmtonly
      files: [ALL]
      commands:
        - name: format
          run: printf CHANGED > ${target}
          output: rewrite
          success_codes: [0]
          in_place: true
          formatter: true
`)
	f := filepath.Join(repoRoot, "a.txt")
	require.NoError(t, os.WriteFile(f, []byte("original"), 0o644))

	_, stderr, err := run2(t, "--config", cfgPath, "check", "--fix", f)
	require.NoError(t, err, "stderr: %s", stderr)
	got, _ := os.ReadFile(f)
	assert.Equal(t, "original", string(got), "check --fix must never run a formatter")
}

func TestCheckRunCmd_FormatBeforeCheckAndFix_ComposeInOrder(t *testing.T) {
	cfgPath, repoRoot := writeLinterFixture(t, []string{"fmtr", "fixer"}, `    - name: fmtr
      files: [ALL]
      commands:
        - name: check
          run: test "$(cat ${target})" = FORMATTED
          output: pass_fail
        - name: format
          run: printf FORMATTED > ${target}
          output: rewrite
          success_codes: [0]
          in_place: true
          formatter: true
    - name: fixer
      files: [ALL]
      commands:
        - name: check
          run: test -f ${target}.fixed
          output: pass_fail
        - name: fix
          run: touch ${target}.fixed
          output: pass_fail
          in_place: true
          success_codes: [0]
`)
	f := filepath.Join(repoRoot, "a.txt")
	require.NoError(t, os.WriteFile(f, []byte("messy"), 0o644))

	stdout, stderr, err := run2(t, "--config", cfgPath, "check", "--format-before-check", "--fix", f)
	require.NoError(t, err, "stderr: %s", stderr)
	assert.Contains(t, stdout, "✔ no issues\n", "both the format-before-check pass and the fix pass must have resolved everything")
	got, _ := os.ReadFile(f)
	assert.Equal(t, "FORMATTED", string(got), "format-before-check ran before the checking pass")
	_, statErr := os.Stat(f + ".fixed")
	assert.NoError(t, statErr, "the fix pass also ran")
}

func TestCheckRunCmd_Fix_ScopedToReportingLinter(t *testing.T) {
	// Two files:[ALL] linters enabled together: "fixer"'s own fix command must run only on the
	// file *it itself* reported a finding for, never on a file only "other" flagged.
	cfgPath, repoRoot := writeLinterFixture(t, []string{"fixer", "other"}, `    - name: fixer
      files: [ALL]
      commands:
        - name: check
          run: test "$(cat ${target})" != BROKEN
          output: pass_fail
        - name: fix
          run: printf FIXED > ${target}
          output: pass_fail
          in_place: true
          success_codes: [0]
    - name: other
      files: [ALL]
      commands:
        - name: check
          run: "false"
          output: pass_fail
`)
	fixTarget := filepath.Join(repoRoot, "needsfix.txt")
	require.NoError(t, os.WriteFile(fixTarget, []byte("BROKEN"), 0o644))
	otherTarget := filepath.Join(repoRoot, "untouched.txt")
	require.NoError(t, os.WriteFile(otherTarget, []byte("SOMETHING-ELSE"), 0o644))

	_, stderr, err := run2(t, "--config", cfgPath, "check", "--fix", fixTarget, otherTarget)
	require.Error(t, err, "stderr: %s", stderr) // "other" always fails on both files, unfixable

	got, _ := os.ReadFile(fixTarget)
	assert.Equal(t, "FIXED", string(got), "fixer's own fix command still ran on the file it itself flagged")
	got, _ = os.ReadFile(otherTarget)
	assert.Equal(t, "SOMETHING-ELSE", string(got), "fixer's own fix command must not touch a file only 'other' flagged")
}

func TestValidFixTargets(t *testing.T) {
	repoRoot := t.TempDir()
	realFile := filepath.Join(repoRoot, "a.txt")
	require.NoError(t, os.WriteFile(realFile, []byte("x"), 0o644))
	subdir := filepath.Join(repoRoot, "sub")
	require.NoError(t, os.MkdirAll(subdir, 0o755))
	outside := t.TempDir() // a sibling temp dir, never inside repoRoot
	escape := filepath.Join(outside, "escape.txt")
	require.NoError(t, os.WriteFile(escape, []byte("x"), 0o644))

	got := validFixTargets([]output.Finding{
		{File: "a.txt"}, // relative -- becomes repoRoot-absolute
		{File: ""},      // empty -- dropped
		{File: "."},     // bare dot -- dropped
		{File: subdir},  // a directory -- dropped
		{File: filepath.Join(repoRoot, "missing.txt")}, // stale/missing -- dropped
		{File: escape}, // a real file, but outside repoRoot -- dropped
		{File: filepath.Join(repoRoot, "..", filepath.Base(repoRoot), "a.txt")}, // resolves back inside -- kept
	}, repoRoot)

	require.Len(t, got, 2)
	assert.Equal(t, realFile, got[0].File)
	assert.Equal(t, realFile, got[1].File)
}

func TestCheckCmd_ReportsConfigMistakes(t *testing.T) {
	const defs = "lint:\n  definitions:\n    - name: g\n  "

	t.Run("unknown linter is an error", func(t *testing.T) {
		path := writeScratchTrunkYAML(t, defs+"enabled: [g, nope@1.0]\n")
		for _, cmd := range []string{"check", "fmt"} {
			_, _, err := run2(t, "--config", path, cmd, filepath.Dir(path))
			require.ErrorContains(t, err, "nope", cmd)
		}
	})
	t.Run("the rest warns", func(t *testing.T) {
		path := writeScratchTrunkYAML(t, "bogus_key: 1\nruntimes: {enabled: [cobol@1]}\n"+defs+"enabled: [g]\n  disabled: [g]\n  threshold: []\n")
		_, stderr, err := run2(t, "--config", path, "check", filepath.Dir(path))
		require.NoError(t, err)
		assert.Contains(t, stderr, `trunk.yaml:1: key "bogus_key" is not supported and has no effect`)
		assert.Contains(t, stderr, `key "threshold" is not supported and has no effect`)
		assert.Contains(t, stderr, "g is both enabled and disabled, it stays disabled")
		assert.Contains(t, stderr, "cobol")
	})
	t.Run("a valid config is silent", func(t *testing.T) {
		path := writeScratchTrunkYAML(t, "version: 0.1\ncli: {version: 1.25.0}\nplugins: {sources: []}\nactions: {enabled: [trunk-upgrade-available]}\n"+defs+"enabled:\n    - g: {}\n")
		_, stderr, err := run2(t, "--config", path, "check", filepath.Dir(path))
		require.NoError(t, err)
		assert.NotContains(t, stderr, "warning")
	})
}
