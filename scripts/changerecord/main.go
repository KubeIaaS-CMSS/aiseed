// Command changerecord fails a diff that changes a contract or decision
// path without the matching record. The path list is scripts/change-record-rules.txt.
// Contract records live in docs/ of the same committed diff. Decision records
// live in numbered docs/adr/ documents with decision and rejected frontmatter.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "change-record: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	// The feature diff is checked before merging. Default-branch and release
	// pipelines do not recheck an already merged feature against a moving base.
	if os.Getenv("CI") != "" && os.Getenv("CI_PIPELINE_SOURCE") != "merge_request_event" && !githubPullRequest() {
		fmt.Println("change-record: non-MR CI pipeline; checked by the merge-request gate")
		return nil
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	head, err := gitRevision(root, "HEAD")
	if err != nil {
		return err
	}
	rulesText, err := gitFile(root, head, "scripts/change-record-rules.txt")
	if err != nil {
		return err
	}
	rules, err := parseRules(rulesText)
	if err != nil {
		return err
	}
	base, err := diffBase(root, head)
	if err != nil {
		if os.Getenv("CI_PIPELINE_SOURCE") == "merge_request_event" || githubPullRequest() {
			return err
		}
		fmt.Printf("NOTE: change-record: %v; skipped\n", err)
		return nil
	}
	files, err := diffNames(root, base, head)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		fmt.Println("change-record: no diff")
		return nil
	}
	contract, decision := classify(rules, files)
	var problems []string
	if len(contract) > 0 {
		records, err := diffNames(root, base, head, "--diff-filter=AM", "--", "docs/")
		if err != nil {
			return err
		}
		if !contractSatisfied(records) {
			problems = append(problems, fmt.Sprintf("contract paths changed without added/updated docs/ or docs/adr/:\n  %s", strings.Join(contract, "\n  ")))
		}
	}
	if len(decision) > 0 {
		recorded, err := adrDecisionRecorded(root, base, head)
		if err != nil {
			return err
		}
		if !recorded {
			problems = append(problems, fmt.Sprintf("decision paths changed without an added/updated numbered docs/adr/ record with a new explicit decision and rejected alternatives:\n  %s", strings.Join(decision, "\n  ")))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s", strings.Join(problems, "\n"))
	}
	fmt.Printf("change-record: ok (%d files, contract %d, decision %d)\n", len(files), len(contract), len(decision))
	return nil
}

func repoRoot() (string, error) {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", fmt.Errorf("not a git checkout")
	}
	return strings.TrimSpace(string(out)), nil
}

// githubPullRequest reports a GitHub Actions run for a pull request. Both
// record classes are checked from its committed diff against its own base.
func githubPullRequest() bool {
	return os.Getenv("GITHUB_ACTIONS") == "true" && strings.HasPrefix(os.Getenv("GITHUB_EVENT_NAME"), "pull_request")
}

func gitRevision(root, ref string) (string, error) {
	out, err := exec.Command("git", "-C", root, "rev-parse", "--verify", ref+"^{commit}").Output()
	if err != nil {
		return "", fmt.Errorf("commit %s unavailable: %w", ref, err)
	}
	return strings.TrimSpace(string(out)), nil
}

func mergeBase(root, head, ref string) (string, error) {
	out, err := exec.Command("git", "-C", root, "merge-base", head, ref).Output()
	if err != nil {
		return "", fmt.Errorf("no merge base with %s (the checkout needs full comparison history)", ref)
	}
	return strings.TrimSpace(string(out)), nil
}

func diffBase(root, head string) (string, error) {
	if os.Getenv("CI_PIPELINE_SOURCE") == "merge_request_event" {
		base := os.Getenv("CI_MERGE_REQUEST_DIFF_BASE_SHA")
		if base == "" {
			return "", fmt.Errorf("GitLab MR requires CI_MERGE_REQUEST_DIFF_BASE_SHA")
		}
		return mergeBase(root, head, base)
	}
	if githubPullRequest() {
		// Use the pull request's own base: another ref would check a different diff.
		baseRef := os.Getenv("GITHUB_BASE_REF")
		if baseRef == "" {
			return "", fmt.Errorf("GitHub pull request requires GITHUB_BASE_REF")
		}
		return mergeBase(root, head, "origin/"+baseRef)
	}
	if base := os.Getenv("CHANGE_RECORD_BASE"); base != "" {
		return mergeBase(root, head, base)
	}
	for _, ref := range []string{"wei/master", "origin/master"} {
		if base, err := mergeBase(root, head, ref); err == nil {
			return base, nil
		}
	}
	return "", fmt.Errorf("no merge base")
}

func diffNames(root, base, head string, filters ...string) ([]string, error) {
	cmd := exec.Command("git", append([]string{"-C", root, "diff", "--no-renames", "--name-only", "-z", base, head}, filters...)...)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git diff: %w", err)
	}
	var files []string
	for _, line := range strings.Split(string(out), "\x00") {
		if line != "" {
			files = append(files, line)
		}
	}
	return files, nil
}

func gitFile(root, revision, name string) (string, error) {
	out, err := exec.Command("git", "-C", root, "show", revision+":"+name).Output()
	if err != nil {
		return "", fmt.Errorf("read committed %s at %s: %w", name, revision, err)
	}
	return string(out), nil
}
