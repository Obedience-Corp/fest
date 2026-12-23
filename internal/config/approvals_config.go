package config

import (
	"context"
	stderrors "errors"
	"path/filepath"
	"strings"

	"github.com/Obedience-Corp/fest/internal/errors"
	"github.com/Obedience-Corp/fest/internal/workspace"
)

// ApprovalMode says who decides a festival's blocking checkpoints.
type ApprovalMode string

const (
	// ApprovalModeHuman sends every blocking checkpoint to a person, even when
	// an approval judge is configured.
	ApprovalModeHuman ApprovalMode = "human"
	// ApprovalModeJudge is the default: a configured judge decides artifact
	// reviews, and a person decides operator attestations.
	ApprovalModeJudge ApprovalMode = "judge"
	// ApprovalModeAuto also lets a configured judge decide operator
	// attestations, so a festival can run unattended.
	ApprovalModeAuto ApprovalMode = "auto"
)

// ApprovalsConfig is the approvals section of .festival/config.yaml and
// fest.yaml. An empty Mode inherits from the layer above.
type ApprovalsConfig struct {
	Mode ApprovalMode `yaml:"mode,omitempty"`
}

// ResolvedApprovals is the effective approval mode and the file that set it.
// Source is empty when no layer set a mode and the default applies.
type ResolvedApprovals struct {
	Mode   ApprovalMode
	Source string
}

// LoadApprovals resolves approvals.mode for a festival: fest.yaml, then the
// workspace's .festival/config.yaml, then the judge default. The layer nearest
// the festival wins in both directions. Unreadable files and unknown modes are
// errors, so a broken setting never resolves to a more permissive mode.
func LoadApprovals(ctx context.Context, festivalPath string) (ResolvedApprovals, error) {
	resolved := ResolvedApprovals{Mode: ApprovalModeJudge}
	if err := ctx.Err(); err != nil {
		return resolved, err
	}
	if festivalPath == "" {
		return resolved, nil
	}

	ws, err := workspace.FindWorkspace(ctx, festivalPath)
	switch {
	case err == nil:
		if ws.FestivalsPath == "" {
			break
		}
		wcfg, err := LoadWorkspaceConfig(ws.FestivalsPath)
		if err != nil {
			return resolved, err
		}
		source := filepath.Join(DotFestivalDir, WorkspaceConfigFileName)
		if err := resolved.apply(wcfg.Approvals, source); err != nil {
			return resolved, err
		}
	case stderrors.Is(err, workspace.ErrNoWorkspace), stderrors.Is(err, workspace.ErrNoCampaign):
	default:
		return resolved, errors.Wrap(err, "resolving approvals.mode")
	}

	fcfg, err := LoadFestivalConfig(festivalPath, "")
	if err != nil {
		return resolved, err
	}
	if err := resolved.apply(fcfg.Approvals, FestivalConfigFileName); err != nil {
		return resolved, err
	}
	return resolved, nil
}

func (r *ResolvedApprovals) apply(cfg ApprovalsConfig, source string) error {
	mode := ApprovalMode(strings.TrimSpace(string(cfg.Mode)))
	switch mode {
	case "":
		return nil
	case ApprovalModeHuman, ApprovalModeJudge, ApprovalModeAuto:
		r.Mode, r.Source = mode, source
		return nil
	default:
		return errors.Validation("invalid approvals.mode in "+source).
			WithField("mode", string(mode)).
			WithHint("approvals.mode must be human, judge or auto")
	}
}
