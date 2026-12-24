package hooks

import (
	"os"

	"github.com/Obedience-Corp/fest/internal/commands/judgesetup"
	"github.com/Obedience-Corp/fest/internal/commands/shared"
	festerrors "github.com/Obedience-Corp/fest/internal/errors"
	"github.com/Obedience-Corp/fest/internal/workspace"
	"github.com/spf13/cobra"
)

func newHooksJudgeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "judge",
		Short: "Set up an approval judge",
		Long: `Set up an approval judge: a second AI that checks finished work, so your agent
waits for you less often. You still approve decisions, such as the plan.

This asks which judge to use, tries it on a small example, and saves it to
festivals/.festival/config.yaml for every festival in the camp. The judge can be
a local model through Obey, or an agent you already pay for.

A person runs this in a terminal. Agents cannot choose their own judge.`,
		Example: "  fest hooks judge",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return festerrors.IO("getting working directory", err)
			}
			ws, err := workspace.FindWorkspace(cmd.Context(), cwd)
			if err != nil {
				return festerrors.Wrap(err, "finding the festivals folder").
					WithHint("run this inside a camp, or run 'fest init' first")
			}
			festivalPath, err := shared.ResolveFestivalPath(cwd, "")
			if err != nil {
				festivalPath = ""
			}
			return judgesetup.New().Run(cmd.Context(), festivalPath, ws.FestivalsPath)
		},
	}
}
