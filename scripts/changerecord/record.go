package main

import (
	"regexp"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

type decisionFrontmatter struct {
	Decision string
	Rejected string
}

var adrPath = regexp.MustCompile(`^docs/adr/[0-9]{4}-[a-z0-9][a-z0-9-]*\.md$`)

func splitFrontmatter(content string) (string, bool) {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(content, "\n")
	if len(lines) < 3 || lines[0] != "---" {
		return "", false
	}
	for i := 1; i < len(lines); i++ {
		if lines[i] == "---" {
			return strings.Join(lines[1:i], "\n"), true
		}
	}
	return "", false
}

func explicitRecordText(node yaml.Node) (string, bool) {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return "", false
	}
	text := strings.Join(strings.Fields(node.Value), " ")
	lower := strings.ToLower(text)
	switch lower {
	case "", "todo", "tbd", "n/a", "na", "none", "unknown", "pending", "not applicable", "yes", "no", "待定", "未定", "无", "暂无", "待补充":
		return "", false
	}
	if strings.HasPrefix(lower, "todo:") || strings.HasPrefix(lower, "tbd:") {
		return "", false
	}
	return text, strings.ContainsFunc(text, unicode.IsLetter)
}

func parseDecision(content string) (decisionFrontmatter, bool) {
	yamlText, ok := splitFrontmatter(content)
	if !ok {
		return decisionFrontmatter{}, false
	}
	var raw struct {
		Decision yaml.Node `yaml:"decision"`
		Rejected yaml.Node `yaml:"rejected"`
	}
	if err := yaml.Unmarshal([]byte(yamlText), &raw); err != nil {
		return decisionFrontmatter{}, false
	}
	decision, decisionOK := explicitRecordText(raw.Decision)
	rejected, rejectedOK := explicitRecordText(raw.Rejected)
	return decisionFrontmatter{Decision: decision, Rejected: rejected}, decisionOK && rejectedOK && !strings.EqualFold(decision, rejected)
}

func decisionRecorded(bodies []string) bool {
	for _, body := range bodies {
		if _, ok := parseDecision(body); ok {
			return true
		}
	}
	return false
}

// adrDecisionRecorded reads only committed source ADRs changed in this feature
// diff. An existing record needs a changed decision pair; a prose-only edit
// cannot recycle a historical choice to authorize unrelated code.
func adrDecisionRecorded(root, base, head string) (bool, error) {
	added, err := diffNames(root, base, head, "--diff-filter=A", "--", "docs/adr/")
	if err != nil {
		return false, err
	}
	modified, err := diffNames(root, base, head, "--diff-filter=M", "--", "docs/adr/")
	if err != nil {
		return false, err
	}
	for _, name := range added {
		if !adrPath.MatchString(name) {
			continue
		}
		body, err := gitFile(root, head, name)
		if err != nil {
			return false, err
		}
		if _, ok := parseDecision(body); ok {
			return true, nil
		}
	}
	for _, name := range modified {
		if !adrPath.MatchString(name) {
			continue
		}
		body, err := gitFile(root, head, name)
		if err != nil {
			return false, err
		}
		current, ok := parseDecision(body)
		if !ok {
			continue
		}
		oldBody, err := gitFile(root, base, name)
		if err != nil {
			return false, err
		}
		previous, _ := parseDecision(oldBody)
		if current != previous {
			return true, nil
		}
	}
	return false, nil
}
