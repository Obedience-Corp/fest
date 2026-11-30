// Package standalone resolves workflow context outside of a festival.
//
// Resolution priority:
//  1. Festival context (delegates to shared.ResolveFestival). Standing inside
//     a festival wins unconditionally. Festival detection walks up parent
//     directories.
//  2. Tracked standalone workflow: a directory with .workflow/workflow.yaml.
//     Detected at cwd only (D013) — does not walk up.
//  3. Anonymous standalone workflow: a directory with WORKFLOW.md only.
//     Detected at cwd only (D013).
//  4. Linked festival: a fest link on cwd or any ancestor. A link to the
//     camp root covers every directory in the camp, so it must not shadow
//     a usable workflow in cwd: a tracked runtime, or a WORKFLOW.md with at
//     least one step. A WORKFLOW.md that yields no step (an unrelated doc
//     that shares the name) leaves the link in charge.
//  5. None: no signal found.
package standalone

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/Obedience-Corp/fest/internal/commands/shared"
	festerrors "github.com/Obedience-Corp/fest/internal/errors"
)

// Mode identifies which workflow context was resolved.
type Mode string

const (
	// ModeNone means no workflow context was found.
	ModeNone Mode = "none"
	// ModeFestival means resolution found a fest festival workflow.
	ModeFestival Mode = "festival"
	// ModeTracked means a standalone .workflow/ runtime is present.
	ModeTracked Mode = "tracked"
	// ModeAnonymous means a WORKFLOW.md exists with no .workflow/ runtime.
	ModeAnonymous Mode = "anonymous"
)

// resolveFestival is a package-level indirection over
// shared.ResolveFestival so tests can inject failures (permission
// denied, I/O) without mutating the host filesystem. Production code
// always uses the real implementation.
var resolveFestival = shared.ResolveFestival

// Result is the typed output of resolution. All paths are absolute.
type Result struct {
	Mode         Mode
	StartDir     string
	FestivalPath string // set when Mode == ModeFestival
	PhasePath    string // set when Mode == ModeFestival and inside a phase
	Linked       bool   // set when Mode == ModeFestival came from a fest link, not from being inside the festival
	WorkflowDoc  string // absolute path to WORKFLOW.md, set for tracked/anonymous/festival-phase
	RuntimeDir   string // absolute path to .workflow/, set when Mode == ModeTracked
}

// Resolve walks from startDir to find the nearest workflow context.
// Standing inside a festival outranks a standalone workflow in cwd; a
// standalone workflow in cwd outranks a festival reached through a link.
func Resolve(ctx context.Context, startDir string) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	absStart, err := filepath.Abs(startDir)
	if err != nil {
		return nil, festerrors.Wrap(err, "resolving start dir")
	}

	// Priority 1: festival context.
	fest, festErr := resolveFestival(absStart, "")
	festPath := fest.Path
	if festErr == nil && festPath != "" {
		if fest.Linked {
			res, err := usableCwdWorkflow(ctx, absStart)
			if err != nil {
				return nil, err
			}
			if res != nil {
				return res, nil
			}
		}
		phasePath := shared.ResolvePhasePath(absStart, festPath)
		workflowDoc := ""
		if phasePath != "" {
			candidate := filepath.Join(phasePath, "WORKFLOW.md")
			if _, statErr := os.Stat(candidate); statErr == nil {
				workflowDoc = candidate
			}
		}
		return &Result{
			Mode:         ModeFestival,
			StartDir:     absStart,
			FestivalPath: festPath,
			PhasePath:    phasePath,
			WorkflowDoc:  workflowDoc,
			Linked:       fest.Linked,
		}, nil
	}
	// A NotFound error means "not inside a festival" — fall through to
	// standalone resolution. Any other error (permission denied, I/O failure
	// while walking) is real and must propagate so the caller does not
	// silently degrade to ModeAnonymous/ModeNone.
	if festErr != nil && !festerrors.Is(festErr, festerrors.ErrCodeNotFound) {
		return nil, festerrors.Wrap(festErr, "resolving festival path")
	}

	// Priority 2 + 3: standalone cwd-only check (D013). Unlike festival
	// detection, standalone WORKFLOW.md detection does not walk up parent
	// directories — `fest next` from a child directory of a workflow does
	// not pick it up.
	return checkCwdForStandalone(ctx, absStart)
}

// usableCwdWorkflow returns the standalone workflow in startDir when it can
// outrank a linked festival, or nil when the link should win.
func usableCwdWorkflow(ctx context.Context, startDir string) (*Result, error) {
	res, err := checkCwdForStandalone(ctx, startDir)
	if err != nil {
		return nil, err
	}
	switch res.Mode {
	case ModeTracked:
		return res, nil
	case ModeAnonymous:
		if ValidateWorkflowDoc(ctx, res.WorkflowDoc) != nil {
			return nil, nil
		}
		return res, nil
	default:
		return nil, nil
	}
}

func checkCwdForStandalone(ctx context.Context, startDir string) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	manifest := filepath.Join(startDir, ".workflow", "workflow.yaml")
	if _, err := os.Stat(manifest); err == nil {
		return &Result{
			Mode:        ModeTracked,
			StartDir:    startDir,
			WorkflowDoc: filepath.Join(startDir, "WORKFLOW.md"),
			RuntimeDir:  filepath.Join(startDir, ".workflow"),
		}, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, festerrors.Wrap(err, "stat workflow manifest")
	}

	doc := filepath.Join(startDir, "WORKFLOW.md")
	if _, err := os.Stat(doc); err == nil {
		return &Result{
			Mode:        ModeAnonymous,
			StartDir:    startDir,
			WorkflowDoc: doc,
		}, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, festerrors.Wrap(err, "stat workflow doc")
	}

	return &Result{Mode: ModeNone, StartDir: startDir}, nil
}
