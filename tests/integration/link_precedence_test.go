//go:build integration
// +build integration

package integration

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestCampRootLinkDoesNotShadowStandaloneWorkflows covers a festival linked to
// the camp root (fest_working_dir "." produces this). The link claims every
// directory in the camp, but a standalone workflow directory must still get
// its own WORKFLOW.md from fest next, and fest create workflow must create a
// standalone workflow there instead of targeting the linked festival.
func TestCampRootLinkDoesNotShadowStandaloneWorkflows(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	container := GetSharedContainer(t)

	const camp = "/tmp/camp-root-link"
	const ritual = camp + "/festivals/ritual/outreach-RI-OR0001"
	_, _ = container.Exec("rm", "-rf", camp)
	_, err := container.Exec("mkdir", "-p", camp+"/festivals/.festival", ritual, camp+"/.campaign/fest")
	require.NoError(t, err)
	require.NoError(t, container.WriteFile(ritual+"/fest.yaml", `version: "1.0"
metadata:
  id: RI-OR0001
  name: outreach
  festival_type: ritual
`))
	for _, doc := range []string{"FESTIVAL_OVERVIEW.md", "FESTIVAL_GOAL.md", "FESTIVAL_RULES.md"} {
		require.NoError(t, container.WriteFile(ritual+"/"+doc, "# Outreach\n"))
	}
	require.NoError(t, container.WriteFile(camp+"/.campaign/fest/navigation.yaml", `version: 1
links:
  outreach-RI-OR0001:
    path: .
    festival_path: festivals/ritual/outreach-RI-OR0001
`))

	t.Run("NextUsesLocalWorkflowDoc", func(t *testing.T) {
		dir := camp + "/workflow/explore/existing"
		_, err := container.Exec("mkdir", "-p", dir)
		require.NoError(t, err)
		require.NoError(t, container.WriteFile(dir+"/steps.json", standaloneStepsJSON))
		out, err := container.RunFestInDir(dir, "create", "workflow", "demo", "--steps-file", dir+"/steps.json", "--no-init")
		require.NoError(t, err, "seed WORKFLOW.md: %s", out)

		out, err = container.RunFestInDir(dir, "next", "--json")
		require.NoError(t, err, "fest next: %s", out)
		require.Contains(t, out, `"mode": "standalone-anonymous"`)
		require.NotContains(t, out, "RITUAL TEMPLATE")
	})

	t.Run("CreateWorkflowWritesToCwd", func(t *testing.T) {
		dir := camp + "/workflow/explore/fresh"
		_, err := container.Exec("mkdir", "-p", dir)
		require.NoError(t, err)
		require.NoError(t, container.WriteFile(dir+"/steps.json", standaloneStepsJSON))

		out, err := container.RunFestInDir(dir, "create", "workflow", "demo", "--steps-file", dir+"/steps.json")
		require.NoError(t, err, "fest create workflow under a camp-root link: %s", out)

		exists, _ := container.CheckFileExists(dir + "/WORKFLOW.md")
		require.True(t, exists, "WORKFLOW.md should be created in cwd")
		exists, _ = container.CheckFileExists(dir + "/.workflow/workflow.yaml")
		require.True(t, exists, ".workflow/workflow.yaml should be created in cwd")

		out, err = container.Exec("find", ritual, "-name", "WORKFLOW.md")
		require.NoError(t, err)
		require.NotContains(t, out, "WORKFLOW.md", "the linked ritual must not receive a workflow")

		out, err = container.RunFestInDir(dir, "next", "--json")
		require.NoError(t, err, "fest next after create: %s", out)
		require.Contains(t, out, `"mode": "standalone-tracked"`)
	})

	t.Run("LinkStillAppliesWithoutWorkflow", func(t *testing.T) {
		dir := camp + "/workflow/explore/plain"
		_, err := container.Exec("mkdir", "-p", dir)
		require.NoError(t, err)

		out, _ := container.RunFestInDir(dir, "next")
		require.Contains(t, out, "RITUAL TEMPLATE IS NOT A RUN")
	})
}
