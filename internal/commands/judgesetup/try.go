package judgesetup

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Obedience-Corp/fest/internal/errors"
)

const judgeSchema = "fest.approval.judge/v1"

type verdict struct {
	SchemaVersion string `json:"schema_version"`
	Decision      string `json:"decision"`
	Reason        string `json:"reason"`
}

var example = map[string]string{
	"PHASE_GOAL.md":       "# Phase Goal: Write a greeting\n\nWrite one friendly greeting in results/greeting.md.\n",
	"GATES.md":            "# Phase Gate\n\n## Step 1: PHASE GOAL\n\n**Question:** Does results/greeting.md hold one friendly greeting?\n\n**Checkpoint:** APPROVAL REQUIRED\n",
	"results/greeting.md": "Hello, and welcome!\n",
}

// try sends the judge a tiny finished phase. Either decision counts: the point
// is that the command runs and answers in the format fest needs.
func (s *Setup) try(ctx context.Context, command, festivalsRoot string) (verdict, error) {
	festival, err := os.MkdirTemp("", "fest-judge-")
	if err != nil {
		return verdict{}, errors.IO("creating the example", err)
	}
	defer func() { _ = os.RemoveAll(festival) }()

	phase := filepath.Join(festival, "001_GREETING")
	for name, body := range example {
		path := filepath.Join(phase, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return verdict{}, errors.IO("creating the example", err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			return verdict{}, errors.IO("creating the example", err)
		}
	}

	request, err := json.Marshal(map[string]any{
		"schema_version": judgeSchema,
		"festival_path":  festival,
		"phase_path":     phase,
		"document":       "GATES.md",
		"step_number":    1,
		"step_name":      "PHASE GOAL",
		"goal":           "Does results/greeting.md hold one friendly greeting?",
		"checkpoint":     "APPROVAL REQUIRED",
		"evidence":       []string{"results/greeting.md"},
	})
	if err != nil {
		return verdict{}, errors.Wrap(err, "encoding the example request")
	}
	out, err := s.Tools.Judge(ctx, command, festivalsRoot, append(request, '\n'))
	if err != nil {
		return verdict{}, err
	}
	return parseVerdict(out)
}

func parseVerdict(out []byte) (verdict, error) {
	var v verdict
	if err := json.Unmarshal(out, &v); err != nil {
		return v, errors.New("its answer wasn't a JSON verdict")
	}
	if v.SchemaVersion != judgeSchema {
		return v, errors.New("its answer wasn't a " + judgeSchema + " verdict")
	}
	if v.Decision != "approve" && v.Decision != "reject" {
		return v, errors.New("its decision must be approve or reject")
	}
	if strings.TrimSpace(v.Reason) == "" {
		return v, errors.New("it gave no reason for its decision")
	}
	return v, nil
}

func (systemTools) Judge(ctx context.Context, command, dir string, request []byte) ([]byte, error) {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return nil, errors.Validation("the judge command is empty")
	}
	cmd := exec.CommandContext(ctx, fields[0], fields[1:]...)
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(request)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, errors.New(msg)
		}
		return nil, errors.Wrap(err, "running the judge")
	}
	return out, nil
}
