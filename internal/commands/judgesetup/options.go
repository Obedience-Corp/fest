package judgesetup

import (
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Obedience-Corp/fest/internal/errors"
	"github.com/Obedience-Corp/fest/internal/hooks"
)

const judgeAgent = "judge-agent"

// provenModel has judged real festivals, so it is offered first when installed.
const provenModel = "qwen3:8b"

// Option is one judge the user can pick. Models leads to a second choice, and
// an option with neither Models nor Command asks for a command.
type Option struct {
	Label   string
	Command string
	Install bool
	Models  []Option
}

// Model is a local model and its size on disk.
type Model struct{ Name, Size string }

// Tools is what the setup needs from the machine.
type Tools interface {
	Has(name string) bool
	LocalModels(ctx context.Context) []Model
	InstallJudgeAgent(ctx context.Context) (string, error)
	Judge(ctx context.Context, command, dir string, request []byte) ([]byte, error)
}

func (s *Setup) options(ctx context.Context) []Option {
	var options []Option
	if s.Tools.Has("ob") {
		var models []Option
		for _, model := range s.Tools.LocalModels(ctx) {
			option := Option{Label: model.Name + "  " + model.Size, Command: "ob judge --provider ollama --model " + model.Name}
			if model.Name == provenModel {
				models = slices.Insert(models, 0, option)
				continue
			}
			models = append(models, option)
		}
		if len(models) > 0 {
			options = append(options, Option{Label: "A local model (free, stays on your computer)", Models: models})
		}
		options = append(options, Option{Label: "Obey, with the model it uses now", Command: "ob judge"})
	}

	installed := s.Tools.Has(judgeAgent)
	if installed || s.Tools.Has("go") {
		for _, agent := range []struct{ name, label string }{
			{"claude", "Claude Code"}, {"codex", "Codex"}, {"grok", "Grok"}, {"fx", "fx"},
		} {
			if !s.Tools.Has(agent.name) {
				continue
			}
			label := agent.label + " (uses your plan)"
			if !installed {
				label += ", installs judge-agent"
			}
			options = append(options, Option{Label: label, Command: judgeAgent + " --agent " + agent.name, Install: !installed})
		}
	}
	return append(options, Option{Label: "Another command"})
}

type systemTools struct{}

func (systemTools) Has(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func (systemTools) LocalModels(ctx context.Context) []Model {
	out, err := exec.CommandContext(ctx, "ollama", "list").Output()
	if err != nil {
		return nil
	}
	return parseModels(string(out))
}

func parseModels(list string) []Model {
	var models []Model
	first := true
	for line := range strings.Lines(list) {
		fields := strings.Fields(line)
		if first || len(fields) < 4 {
			first = false
			continue
		}
		if !strings.Contains(fields[0], "embed") {
			models = append(models, Model{Name: fields[0], Size: fields[2] + " " + fields[3]})
		}
	}
	return models
}

func (systemTools) InstallJudgeAgent(ctx context.Context) (string, error) {
	fields := strings.Fields(hooks.JudgeInstallCommand)
	if out, err := exec.CommandContext(ctx, fields[0], fields[1:]...).CombinedOutput(); err != nil {
		return "", errors.Wrap(err, strings.TrimSpace(string(out)))
	}
	if _, err := exec.LookPath(judgeAgent); err == nil {
		return judgeAgent, nil
	}
	dir, err := goBinDir(ctx)
	if err != nil {
		return "", err
	}
	binary, err := exec.LookPath(filepath.Join(dir, judgeAgent))
	if err != nil {
		return "", errors.Wrap(err, "finding judge-agent after the install")
	}
	if strings.ContainsAny(binary, " \t") {
		return "", errors.Validation("judge-agent was installed in a folder with a space in its name").
			WithField("path", binary).
			WithHint("add that folder to your PATH and run the setup again")
	}
	return binary, nil
}

func goBinDir(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "go", "env", "GOBIN", "GOPATH").Output()
	if err != nil {
		return "", errors.Wrap(err, "reading the go install folder")
	}
	gobin, gopath, _ := strings.Cut(string(out), "\n")
	if gobin = strings.TrimSpace(gobin); gobin != "" {
		return gobin, nil
	}
	first := filepath.SplitList(strings.TrimSpace(gopath))
	if len(first) == 0 {
		return "", errors.Validation("go has no install folder")
	}
	return filepath.Join(first[0], "bin"), nil
}
