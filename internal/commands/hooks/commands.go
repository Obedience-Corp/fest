package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Obedience-Corp/fest/internal/commands/shared"
	"github.com/Obedience-Corp/fest/internal/config"
	festerrors "github.com/Obedience-Corp/fest/internal/errors"
	"github.com/Obedience-Corp/fest/internal/hooks"
	"github.com/Obedience-Corp/fest/internal/scope"
	"github.com/Obedience-Corp/fest/internal/workspace"
	"github.com/spf13/cobra"
)

// NewHooksCommand creates the hooks inspection command group.
func NewHooksCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hooks",
		Short: "Inspect lifecycle hooks and set up the approval judge",
		Long: `Inspect the hooks resolved from the machine, festivals, and festival layers.

Available Commands:
  judge  Set up an approval judge: a second AI that checks finished work
  list   Show the effective resolved hook set with source layers and shadow diffs
  notifications   Inspect machine-local PRESENT and approval notifications`,
		Annotations: map[string]string{
			"scope": string(scope.Global),
		},
	}
	cmd.AddCommand(newHooksJudgeCmd(), newHooksListCmd(), newNotificationsCmd())
	return cmd
}

func newHooksListCmd() *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "Show the effective resolved hook set",
		Example: `  fest hooks list
  fest hooks list --json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runHooksList(cmd.Context(), jsonOutput)
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Output in JSON format")
	return cmd
}

// hooksListSchema identifies the structured resolved-hook contract.
// Consumers should treat any object carrying this schema_version as stable.
const hooksListSchema = "fest.hooks.list/v1"

type hooksListJSON struct {
	SchemaVersion string              `json:"schema_version"`
	Enabled       bool                `json:"enabled"`
	Levels        map[string]bool     `json:"levels"`
	Hooks         []hooksListHookJSON `json:"hooks"`
}

type hooksListHookJSON struct {
	Name    string                `json:"name"`
	Source  string                `json:"source"`
	Enabled bool                  `json:"enabled"`
	Command string                `json:"command"`
	Fail    string                `json:"fail"`
	Timeout string                `json:"timeout"`
	Shadows []hooksListShadowJSON `json:"shadows"`
}

type hooksListShadowJSON struct {
	Source  string `json:"source"`
	Command string `json:"command"`
	Differs bool   `json:"differs"`
}

func runHooksList(ctx context.Context, jsonOutput bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	festivalPath, err := resolveFestivalPath(ctx)
	if err != nil {
		return err
	}
	eff, err := hooks.LoadAndResolve(ctx, festivalPath)
	if err != nil {
		return festerrors.Wrap(err, "resolving hooks")
	}
	view := buildHooksListView(eff)
	if jsonOutput {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(view)
	}
	printHooksListText(view, missingWorkspaceConfigHint(ctx, festivalPath))
	return nil
}

// missingWorkspaceConfigHint returns one line naming the absent
// festivals/.festival/config.yaml and the commands that create it, or "" when
// the file exists or the workspace cannot be resolved. The text listing reads
// the hint; the JSON view is a pinned contract and does not carry it.
func missingWorkspaceConfigHint(ctx context.Context, festivalPath string) string {
	ws, err := workspace.FindWorkspace(ctx, festivalPath)
	if err != nil || ws.FestivalsPath == "" || config.WorkspaceConfigExists(ws.FestivalsPath) {
		return ""
	}
	return workspaceConfigHintLine(filepath.Join(filepath.Base(ws.FestivalsPath), config.DotFestivalDir, config.WorkspaceConfigFileName))
}

func workspaceConfigHintLine(configPath string) string {
	return fmt.Sprintf("No %s yet: 'fest system update' or 'fest init' creates it with this block commented out.", configPath)
}

func resolveFestivalPath(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", festerrors.IO("getting working directory", err)
	}
	path, err := shared.ResolveFestivalPath(cwd, "")
	if err != nil {
		return "", festerrors.Wrap(err, "resolving festival path").
			WithHint("run from a festival directory or a linked project")
	}
	return path, nil
}

func buildHooksListView(eff *hooks.Effective) hooksListJSON {
	view := hooksListJSON{
		SchemaVersion: hooksListSchema,
		Enabled:       true,
		Levels:        map[string]bool{},
		Hooks:         []hooksListHookJSON{},
	}
	if eff == nil {
		return view
	}
	view.Enabled = eff.Enabled
	for k, v := range eff.Levels {
		view.Levels[k] = v
	}
	names := make([]string, 0, len(eff.Hooks))
	for name := range eff.Hooks {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		h := eff.Hooks[name]
		entry := hooksListHookJSON{
			Name:    name,
			Source:  string(h.Source),
			Enabled: h.Enabled,
			Command: h.Command,
			Fail:    string(h.Fail),
			Timeout: h.Timeout.String(),
			Shadows: []hooksListShadowJSON{},
		}
		for _, s := range h.Shadowed {
			entry.Shadows = append(entry.Shadows, hooksListShadowJSON{
				Source:  string(s.Source),
				Command: s.Def.Command,
				Differs: true,
			})
		}
		view.Hooks = append(view.Hooks, entry)
	}
	return view
}

func printHooksListText(view hooksListJSON, missingConfigHint string) {
	fmt.Printf("hooks.enabled: %v\n", view.Enabled)
	if len(view.Levels) > 0 {
		keys := make([]string, 0, len(view.Levels))
		for k := range view.Levels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%v", k, view.Levels[k]))
		}
		fmt.Printf("hooks.levels: %s\n", strings.Join(parts, " "))
	}
	if len(view.Hooks) == 0 {
		fmt.Println("No hooks configured. The most useful one is the approval judge, which lets agents pass blocking checkpoints on evidence.")
		for _, line := range hooks.JudgeSetupLines() {
			fmt.Println("  " + line)
		}
		if missingConfigHint != "" {
			fmt.Println("  " + missingConfigHint)
		}
		return
	}
	fmt.Println()
	for _, h := range view.Hooks {
		enabled := "enabled"
		if !h.Enabled {
			enabled = "disabled"
		}
		fmt.Printf("%s   [%s]   %s   fail=%s  timeout=%s\n",
			h.Name, h.Source, enabled, h.Fail, h.Timeout)
		fmt.Printf("  command: %s\n", h.Command)
		if len(h.Shadows) > 0 {
			fmt.Println("  shadows:")
			for _, s := range h.Shadows {
				fmt.Printf("    [%s]  command=%q           (differs)\n", s.Source, s.Command)
			}
		}
	}
}
