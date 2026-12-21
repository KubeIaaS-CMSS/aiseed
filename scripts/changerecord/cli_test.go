package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var cliBinary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "changerecord-cli-")
	if err != nil {
		panic(err)
	}
	cliBinary = filepath.Join(dir, "changerecord")
	cmd := exec.Command("go", "build", "-o", cliBinary, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		os.RemoveAll(dir)
		panic(string(out) + err.Error())
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func gitCLI(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeCLI(t *testing.T, root, name, body string) {
	t.Helper()
	file := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func newCLIRepo(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	gitCLI(t, root, "init", "-b", "master")
	writeCLI(t, root, "scripts/change-record-rules.txt", "decision\tinternal/agent/modelsync/**\ncontract\tinternal/server/api/errors.go\n")
	writeCLI(t, root, "internal/agent/modelsync/payload.go", "original\n")
	writeCLI(t, root, "internal/server/api/errors.go", "original\n")
	writeCLI(t, root, "docs/reference/old.md", "old record\n")
	gitCLI(t, root, "add", ".")
	gitCLI(t, root, "commit", "-m", "base")
	base := gitCLI(t, root, "rev-parse", "HEAD")
	gitCLI(t, root, "switch", "-c", "work/record")
	writeCLI(t, root, "internal/agent/modelsync/payload.go", "changed\n")
	gitCLI(t, root, "add", ".")
	gitCLI(t, root, "commit", "-m", "decision change")
	return root, base
}

func runCLI(t *testing.T, root, base string, extra ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(cliBinary)
	cmd.Dir = root
	for _, v := range os.Environ() {
		key, _, _ := strings.Cut(v, "=")
		if key == "CI" || strings.HasPrefix(key, "CI_") || strings.HasPrefix(key, "CHANGE_RECORD_") || key == "GITLAB_TOKEN" ||
			strings.HasPrefix(key, "GITHUB_") {
			continue
		}
		cmd.Env = append(cmd.Env, v)
	}
	cmd.Env = append(cmd.Env, "CHANGE_RECORD_BASE="+base, "CHANGE_RECORD_BRANCH=work/record")
	cmd.Env = append(cmd.Env, extra...)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return string(out), 0
	}
	if e, ok := err.(*exec.ExitError); ok {
		return string(out), e.ExitCode()
	}
	t.Fatal(err)
	return "", -1
}

func TestCLIRenameKeepsControlledSourcePath(t *testing.T) {
	root, base := newCLIRepo(t)
	gitCLI(t, root, "reset", "--hard", base)
	if err := os.MkdirAll(filepath.Join(root, "internal/agent/transport"), 0755); err != nil {
		t.Fatal(err)
	}
	gitCLI(t, root, "mv", "internal/agent/modelsync/payload.go", "internal/agent/transport/payload.go")
	gitCLI(t, root, "commit", "-m", "move transport")
	out, code := runCLI(t, root, base)
	if code == 0 {
		t.Fatalf("moving controlled source still needs a record: %s", out)
	}
}

const validADR = "---\ndecision: Keep direct node-to-node sync to avoid server relay bandwidth.\nrejected: Relay all payloads through the server because it becomes a bottleneck.\n---\n\n# ADR 0001: Sync transport\n"

func commitCLI(t *testing.T, root, message string) {
	t.Helper()
	gitCLI(t, root, "add", ".")
	gitCLI(t, root, "commit", "-m", message)
}

func TestCLIDecisionRecordUsesSameCommittedDiffInEveryEnvironment(t *testing.T) {
	for _, environment := range []string{"local", "gitlab", "github"} {
		for _, record := range []string{"missing", "valid", "uncommitted", "staged", "deleted", "historical", "unchanged decision", "whitespace only", "updated decision", "renamed", "copied", "renamed prose", "copied whitespace", "renamed changed decision", "copied changed decision", "translation", "index", "outside ADR", "placeholder", "malformed"} {
			t.Run(environment+"/"+record, func(t *testing.T) {
				root, base := newCLIRepo(t)
				name := "docs/adr/0001-sync-transport.md"
				if record == "historical" || record == "deleted" || record == "unchanged decision" || record == "whitespace only" || record == "updated decision" || strings.HasPrefix(record, "renamed") || strings.HasPrefix(record, "copied") {
					gitCLI(t, root, "reset", "--hard", base)
					writeCLI(t, root, name, validADR)
					commitCLI(t, root, "historical record")
					base = gitCLI(t, root, "rev-parse", "HEAD")
					writeCLI(t, root, "internal/agent/modelsync/payload.go", "changed\n")
					commitCLI(t, root, "decision change")
				}
				switch record {
				case "valid", "uncommitted", "staged":
					writeCLI(t, root, name, validADR)
				case "deleted":
					gitCLI(t, root, "rm", name)
				case "unchanged decision":
					writeCLI(t, root, name, validADR+"\nCorrected a typo.\n")
				case "whitespace only":
					writeCLI(t, root, name, strings.Replace(validADR, "Keep direct", "Keep   direct", 1))
				case "updated decision":
					writeCLI(t, root, name, strings.Replace(validADR, "Keep direct", "Prefer authenticated direct", 1))
				case "renamed", "copied", "renamed prose", "copied whitespace", "renamed changed decision", "copied changed decision":
					newName := "docs/adr/0002-renamed-sync-transport.md"
					body := validADR
					if strings.HasPrefix(record, "renamed") {
						gitCLI(t, root, "mv", name, newName)
					}
					if strings.Contains(record, "changed decision") {
						body = strings.Replace(body, "Keep direct", "Prefer authenticated direct", 1)
					}
					if record == "copied whitespace" {
						body = strings.Replace(body, "Keep direct", "Keep   direct", 1)
					}
					if record == "renamed prose" {
						body += "\nCorrected an explanation without changing the choice.\n"
					}
					writeCLI(t, root, newName, body)
				case "translation":
					writeCLI(t, root, "docs-en/adr/0001-sync-transport.md", validADR)
				case "index":
					writeCLI(t, root, "docs/adr/README.md", validADR)
				case "outside ADR":
					writeCLI(t, root, "docs/reference/0001-sync-transport.md", validADR)
				case "placeholder":
					writeCLI(t, root, name, "---\ndecision: TBD\nrejected: TODO\n---\n")
				case "malformed":
					writeCLI(t, root, name, "---\ndecision: [unfinished\nrejected: server relay\n---\n")
				}
				if record == "staged" {
					gitCLI(t, root, "add", ".")
				}
				if record != "missing" && record != "historical" && record != "uncommitted" && record != "staged" {
					commitCLI(t, root, "record update")
				}
				var env []string
				switch environment {
				case "gitlab":
					env = []string{"CI=true", "CI_PIPELINE_SOURCE=merge_request_event", "CI_MERGE_REQUEST_DIFF_BASE_SHA=" + base}
				case "github":
					gitCLI(t, root, "update-ref", "refs/remotes/origin/main", base)
					env = []string{"CI=true", "GITHUB_ACTIONS=true", "GITHUB_EVENT_NAME=pull_request", "GITHUB_BASE_REF=main"}
				}
				out, code := runCLI(t, root, base, env...)
				wantOK := record == "valid" || record == "updated decision" || record == "renamed changed decision" || record == "copied changed decision"
				if (code == 0) != wantOK {
					t.Fatalf("exit %d, wantOK %v: %s", code, wantOK, out)
				}
				if !wantOK && !strings.Contains(out, "decision paths changed") {
					t.Fatalf("failure must explain missing decision record: %s", out)
				}
			})
		}
	}
}

func TestCLIDecisionRecordReadsCommittedContent(t *testing.T) {
	root, base := newCLIRepo(t)
	name := "docs/adr/0001-sync-transport.md"
	writeCLI(t, root, name, "---\ndecision: TBD\nrejected: TODO\n---\n")
	commitCLI(t, root, "incomplete record")
	writeCLI(t, root, name, validADR)
	if out, code := runCLI(t, root, base); code == 0 {
		t.Fatalf("uncommitted valid fields cannot replace committed placeholders: %s", out)
	}
}

func TestCLIUncommittedRulesCannotHideTrigger(t *testing.T) {
	root, base := newCLIRepo(t)
	writeCLI(t, root, "scripts/change-record-rules.txt", "# no triggers\n")
	if out, code := runCLI(t, root, base); code == 0 {
		t.Fatalf("uncommitted rules cannot bypass gate: %s", out)
	}
}

func TestCLIGitLabMissingMergeBaseFails(t *testing.T) {
	root, base := newCLIRepo(t)
	for _, ref := range []string{"", "1111111111111111111111111111111111111111"} {
		t.Run(ref, func(t *testing.T) {
			out, code := runCLI(t, root, base, "CI=true", "CI_PIPELINE_SOURCE=merge_request_event", "CI_MERGE_REQUEST_DIFF_BASE_SHA="+ref)
			if code == 0 {
				t.Fatalf("unknown GitLab MR diff must fail: %s", out)
			}
		})
	}
}

func TestCLIMergedPipelineDoesNotRecheckFeatureDiff(t *testing.T) {
	root, base := newCLIRepo(t)
	for _, source := range []string{"push", "schedule", "web"} {
		out, code := runCLI(t, root, base, "CI=true", "CI_PIPELINE_SOURCE="+source)
		if code != 0 || !strings.Contains(out, "non-MR") {
			t.Fatalf("%s pipeline must not recheck merged feature diff: %d %s", source, code, out)
		}
	}
}

func TestCLIContractNeedsUpdatedSourceDocs(t *testing.T) {
	root, base := newCLIRepo(t)
	gitCLI(t, root, "reset", "--hard", base)
	writeCLI(t, root, "internal/server/api/errors.go", "changed\n")
	gitCLI(t, root, "add", ".")
	gitCLI(t, root, "commit", "-m", "contract change")
	if out, code := runCLI(t, root, base); code == 0 {
		t.Fatalf("missing docs must fail: %s", out)
	}
	writeCLI(t, root, "docs-site/README.md", "site copy\n")
	gitCLI(t, root, "add", ".")
	gitCLI(t, root, "commit", "-m", "a copy outside docs")
	if out, code := runCLI(t, root, base); code == 0 {
		t.Fatalf("a page outside docs must fail: %s", out)
	}
	writeCLI(t, root, "docs-en/reference/api.md", "translated contract\n")
	commitCLI(t, root, "translation only")
	if out, code := runCLI(t, root, base); code == 0 {
		t.Fatalf("translation-only record must fail: %s", out)
	}
	writeCLI(t, root, "docs/reference/api.md", "new contract\n")
	if out, code := runCLI(t, root, base); code == 0 {
		t.Fatalf("uncommitted source docs must fail: %s", out)
	}
	gitCLI(t, root, "add", ".")
	gitCLI(t, root, "commit", "-m", "source record")
	if out, code := runCLI(t, root, base); code != 0 {
		t.Fatalf("updated source docs must pass: %s", out)
	}
}

func TestCLIDeletingDocsDoesNotRecordContract(t *testing.T) {
	root, base := newCLIRepo(t)
	gitCLI(t, root, "reset", "--hard", base)
	writeCLI(t, root, "internal/server/api/errors.go", "changed\n")
	gitCLI(t, root, "rm", "docs/reference/old.md")
	gitCLI(t, root, "add", ".")
	gitCLI(t, root, "commit", "-m", "delete old doc with contract change")
	if out, code := runCLI(t, root, base); code == 0 {
		t.Fatalf("deleting docs does not describe the contract: %s", out)
	}
}

// A GitHub pull request is a merge gate too: contract records are checked
// from its own diff against its own base branch.
func TestCLIGitHubPullRequestChecksContractRecords(t *testing.T) {
	root, base := newCLIRepo(t)
	gitCLI(t, root, "reset", "--hard", base)
	gitCLI(t, root, "update-ref", "refs/remotes/origin/main", base)
	writeCLI(t, root, "internal/server/api/errors.go", "changed\n")
	gitCLI(t, root, "add", ".")
	gitCLI(t, root, "commit", "-m", "contract change")
	github := []string{"CI=true", "GITHUB_ACTIONS=true", "GITHUB_EVENT_NAME=pull_request", "GITHUB_BASE_REF=main", "GITHUB_HEAD_REF=work/record"}
	// CHANGE_RECORD_BASE (set by runCLI) names the head itself: were it used,
	// the diff would be empty and the gate would pass.
	head := gitCLI(t, root, "rev-parse", "HEAD")
	out, code := runCLI(t, root, head, github...)
	if code == 0 || !strings.Contains(out, "contract paths changed") || !strings.Contains(out, "internal/server/api/errors.go") {
		t.Fatalf("missing docs must fail on a GitHub pull request: %d %s", code, out)
	}
	writeCLI(t, root, "docs/reference/api.md", "new contract\n")
	gitCLI(t, root, "add", ".")
	gitCLI(t, root, "commit", "-m", "source record")
	if out, code := runCLI(t, root, head, github...); code != 0 || !strings.Contains(out, "contract 1") {
		t.Fatalf("updated source docs must pass: %d %s", code, out)
	}
}

// Without the pull request's base the diff is unknown, and an unknown diff is
// a failure, not a skip.
func TestCLIGitHubPullRequestNeedsItsBase(t *testing.T) {
	root, base := newCLIRepo(t)
	out, code := runCLI(t, root, base, "CI=true", "GITHUB_ACTIONS=true", "GITHUB_EVENT_NAME=pull_request", "GITHUB_BASE_REF=main")
	if code == 0 || !strings.Contains(out, "no merge base with origin/main") {
		t.Fatalf("a missing base must fail: %d %s", code, out)
	}
}

func TestCLIGitHubNonPullRequestRunIsNotTheGate(t *testing.T) {
	root, base := newCLIRepo(t)
	for _, event := range []string{"push", "workflow_dispatch", "schedule"} {
		out, code := runCLI(t, root, base, "CI=true", "GITHUB_ACTIONS=true", "GITHUB_EVENT_NAME="+event)
		if code != 0 || !strings.Contains(out, "non-MR") {
			t.Fatalf("%s run must not act as the merge gate: %d %s", event, code, out)
		}
	}
}
