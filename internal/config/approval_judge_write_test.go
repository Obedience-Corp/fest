package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeWorkspaceConfig(t *testing.T, body string) (root, path string) {
	t.Helper()
	root = t.TempDir()
	path = filepath.Join(root, DotFestivalDir, WorkspaceConfigFileName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, path
}

func TestSetApprovalJudge(t *testing.T) {
	const command = "ob judge --provider ollama --model qwen3:8b"
	tests := []struct {
		name string
		body string
		keep []string
	}{
		{"no hooks", "# mine\nversion: \"1.0\"\nagent:\n  strict_mode: true # keep strict\n", []string{"# mine", "strict_mode: true # keep strict"}},
		{"other hook", "version: \"1.0\"\nhooks:\n  definitions:\n    lint: # runs on tasks\n      command: just lint\napprovals:\n  mode: judge\n", []string{"# runs on tasks", "command: just lint", "mode: judge"}},
		{"empty hooks", "version: \"1.0\"\nhooks:\n", nil},
		{"flow style", "version: \"1.0\"\nhooks: {definitions: {}}\n", nil},
		{"no trailing newline", "version: \"1.0\"", nil},
		{"empty file", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, path := writeWorkspaceConfig(t, tt.body)
			if _, err := SetApprovalJudge(root, command); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadWorkspaceConfig(root)
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.Hooks.Definitions["approval_judge"].Command; got != command {
				t.Fatalf("command = %q", got)
			}
			data, _ := os.ReadFile(path)
			for _, want := range tt.keep {
				if !strings.Contains(string(data), want) {
					t.Errorf("lost %q:\n%s", want, data)
				}
			}
		})
	}
}

func TestSetApprovalJudgeUncommentsTheShippedExample(t *testing.T) {
	root := t.TempDir()
	path, err := SetApprovalJudge(root, "ob judge")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "# hooks:") || strings.Count(string(data), "approval_judge:") != 1 {
		t.Fatalf("the commented example is still there:\n%s", data)
	}
	if !strings.Contains(string(data), "# approvals:") {
		t.Fatalf("the approvals example is gone:\n%s", data)
	}
}

func TestSetApprovalJudgeKeepsAnExistingJudge(t *testing.T) {
	for _, extra := range []string{"", "      enabled: false\n"} {
		body := "version: \"1.0\"\nhooks:\n  definitions:\n    approval_judge:\n      command: mine\n" + extra
		root, path := writeWorkspaceConfig(t, body)
		if _, err := SetApprovalJudge(root, "ob judge"); err == nil {
			t.Fatal("expected a refusal")
		}
		if data, _ := os.ReadFile(path); string(data) != body {
			t.Fatalf("file changed:\n%s", data)
		}
	}
}

func TestSetApprovalJudgeLeavesABrokenFileAlone(t *testing.T) {
	const body = "version: [\n"
	root, path := writeWorkspaceConfig(t, body)
	if _, err := SetApprovalJudge(root, "ob judge"); err == nil {
		t.Fatal("expected an error")
	}
	if data, _ := os.ReadFile(path); string(data) != body {
		t.Fatalf("file changed:\n%s", data)
	}
}
