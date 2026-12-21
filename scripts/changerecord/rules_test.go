package main

import (
	"os"
	"testing"
)

func TestClassifyBusFixDoesNotTrigger(t *testing.T) {
	rules, err := parseRules(mustRules(t))
	if err != nil {
		t.Fatal(err)
	}
	contract, decision := classify(rules, []string{
		"internal/server/bus/bus.go",
		"internal/server/bus/bus_test.go",
	})
	if len(contract) != 0 || len(decision) != 0 {
		t.Fatalf("bus fix triggered contract=%v decision=%v", contract, decision)
	}
}

func TestContractRequiresDocs(t *testing.T) {
	rules, err := parseRules(mustRules(t))
	if err != nil {
		t.Fatal(err)
	}
	files := []string{"internal/server/api/errors.go", "internal/server/api/errors_test.go"}
	contract, _ := classify(rules, files)
	if len(contract) != 1 || contract[0] != "internal/server/api/errors.go" {
		t.Fatalf("contract = %v", contract)
	}
	if contractSatisfied(files) {
		t.Fatal("test file must not satisfy the docs requirement")
	}
	if !contractSatisfied(append(files, "docs/reference/api.md")) {
		t.Fatal("docs/ change should satisfy")
	}
	if contractSatisfied([]string{"docs-site/README.md"}) {
		t.Fatal("a page outside docs/ must not satisfy")
	}
}

func TestDecisionRecord(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"explicit", "decision: Keep the random port for isolated test servers\nrejected: A fixed port range would collide across concurrent runs", true},
		{"Chinese", "decision: 保持随机端口以避免并发测试互相冲突\nrejected: 固定端口范围不能保证跨进程隔离", true},
		{"missing", "title: incomplete", false},
		{"empty", "decision: ''\nrejected: server relay", false},
		{"placeholder", "decision: TBD\nrejected: TODO", false},
		{"null", "decision: null\nrejected: server relay", false},
		{"boolean", "decision: true\nrejected: server relay", false},
		{"number", "decision: 12345\nrejected: server relay", false},
		{"list", "decision: [direct sync]\nrejected: server relay", false},
		{"map", "decision: {choice: direct sync}\nrejected: server relay", false},
		{"same fields", "decision: keep direct sync\nrejected: keep direct sync", false},
		{"punctuation", "decision: '...'\nrejected: '---'", false},
		{"malformed", "decision: [unfinished\nrejected: server relay", false},
		{"duplicate", "decision: direct sync\ndecision: server relay\nrejected: local sync", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := decisionRecorded([]string{"---\n" + tc.body + "\n---\n"}); got != tc.want {
				t.Fatalf("recorded = %v, want %v", got, tc.want)
			}
		})
	}
	if decisionRecorded([]string{"---\ndecision: keep direct sync\nrejected: server relay\n---invalid\n"}) {
		t.Fatal("frontmatter needs an exact closing delimiter")
	}
}

func TestRealRulesLeaveBusAlone(t *testing.T) {
	raw, err := os.ReadFile("../change-record-rules.txt")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := parseRules(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	contract, decision := classify(rules, []string{
		"internal/server/bus/bus.go",
		"internal/server/bus/bus_test.go",
	})
	if len(contract) != 0 || len(decision) != 0 {
		t.Fatalf("bus fix triggered contract=%v decision=%v", contract, decision)
	}
}

func mustRules(t *testing.T) string {
	t.Helper()
	return `# comment
contract	internal/server/api/errors.go
decision	internal/agent/modelsync/**
`
}
