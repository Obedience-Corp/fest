package bundled

import (
	"path"
	"testing"

	"github.com/Obedience-Corp/fest/internal/guidance/workflow"
	"github.com/Obedience-Corp/fest/methodology"
)

// A person who has just approved a phase must not be asked about it again, so
// each shipped phase type has one blocking checkpoint across WORKFLOW.md and
// GATES.md. Requirements and plans go to a person even with a judge configured.
func TestShippedPhasesAskOnce(t *testing.T) {
	t.Parallel()

	tests := []struct {
		phase string
		file  string
		step  string
		class workflow.CheckpointClass
	}{
		{"ingest", "WORKFLOW.md", "PRESENT", workflow.CheckpointClassOperatorAttestation},
		{"planning", "WORKFLOW.md", "PRESENT", workflow.CheckpointClassOperatorAttestation},
		{"research", "WORKFLOW.md", "PRESENT", workflow.CheckpointClassArtifactReview},
		{"implementation", "GATES.md", "PHASE GOAL", workflow.CheckpointClassArtifactReview},
		{"review", "GATES.md", "PHASE GOAL", workflow.CheckpointClassArtifactReview},
		{"non_coding_action", "GATES.md", "PHASE GOAL", workflow.CheckpointClassArtifactReview},
	}

	for _, tt := range tests {
		t.Run(tt.phase, func(t *testing.T) {
			t.Parallel()
			type found struct {
				file, step string
				class      workflow.CheckpointClass
			}
			var got []found
			for _, file := range []string{"WORKFLOW.md", "GATES.md"} {
				data, err := methodology.FS.ReadFile(path.Join(methodology.Root, ".festival/templates/phases", tt.phase, file))
				if err != nil {
					if file == "WORKFLOW.md" {
						continue
					}
					t.Fatalf("read %s: %v", file, err)
				}
				steps, err := workflow.NewParser().ParseContent(t.Context(), string(data))
				if err != nil {
					t.Fatalf("parse %s: %v", file, err)
				}
				if len(steps) == 0 {
					t.Fatalf("%s has no steps", file)
				}
				for _, s := range steps {
					if s.Checkpoint.IsBlocking() {
						got = append(got, found{file, s.Name, workflow.ClassifyCheckpoint(s)})
					}
				}
			}
			want := found{tt.file, tt.step, tt.class}
			if len(got) != 1 || got[0] != want {
				t.Fatalf("blocking checkpoints = %+v, want only %+v", got, want)
			}
		})
	}
}
