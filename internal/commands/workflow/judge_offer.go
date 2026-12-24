package workflow

import (
	"context"

	"github.com/Obedience-Corp/fest/internal/commands/judgesetup"
	"github.com/Obedience-Corp/fest/internal/config"
)

// offerJudgeSetup follows a person's approval, which is when a judge would have
// helped. A workspace where a person decides everything is not asked.
func offerJudgeSetup(ctx context.Context) {
	nav, err := getWorkflowNavigator(ctx)
	if err != nil {
		return
	}
	if policy := nav.ApprovalPolicy(); policy.Err != nil || policy.Mode == config.ApprovalModeHuman {
		return
	}
	festivalsRoot, err := approvalJudgeFestivalsRoot(ctx, nav)
	if err != nil {
		return
	}
	judgesetup.New().Offer(ctx, nav.Ctx.FestivalPath, festivalsRoot)
}
