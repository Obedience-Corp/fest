package config

import (
	"strings"
	"testing"

	"github.com/Obedience-Corp/fest/internal/yamlutil"
	"gopkg.in/yaml.v3"
)

func TestResolvedApprovalsNearestLayerWins(t *testing.T) {
	const ws, fest = "workspace", "festival"
	tests := []struct {
		workspace, festival ApprovalMode
		want                ApprovalMode
		source              string
	}{
		{"", "", ApprovalModeJudge, ""},
		{ApprovalModeAuto, "", ApprovalModeAuto, ws},
		{"", ApprovalModeAuto, ApprovalModeAuto, fest},
		{ApprovalModeAuto, ApprovalModeHuman, ApprovalModeHuman, fest},
		{ApprovalModeHuman, ApprovalModeAuto, ApprovalModeAuto, fest},
		{ApprovalModeAuto, ApprovalModeJudge, ApprovalModeJudge, fest},
	}
	for _, tt := range tests {
		t.Run(string(tt.workspace)+"_"+string(tt.festival), func(t *testing.T) {
			got := ResolvedApprovals{Mode: ApprovalModeJudge}
			if err := got.apply(ApprovalsConfig{Mode: tt.workspace}, ws); err != nil {
				t.Fatal(err)
			}
			if err := got.apply(ApprovalsConfig{Mode: tt.festival}, fest); err != nil {
				t.Fatal(err)
			}
			if got.Mode != tt.want || got.Source != tt.source {
				t.Fatalf("got %+v, want mode %q from %q", got, tt.want, tt.source)
			}
		})
	}
}

func TestResolvedApprovalsRejectsUnknownMode(t *testing.T) {
	got := ResolvedApprovals{Mode: ApprovalModeJudge}
	err := got.apply(ApprovalsConfig{Mode: "yolo"}, FestivalConfigFileName)
	if err == nil || !strings.Contains(err.Error(), FestivalConfigFileName) {
		t.Fatalf("want an error naming %s, got %v", FestivalConfigFileName, err)
	}
	if got.Mode != ApprovalModeJudge || got.Source != "" {
		t.Fatalf("an invalid mode must not change the result: %+v", got)
	}
}

func TestApprovalsRoundTripsThroughFestivalConfig(t *testing.T) {
	cfg := DefaultFestivalConfig()
	data, err := yamlutil.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "approvals") {
		t.Fatalf("unset approvals must not be written:\n%s", data)
	}

	cfg.Approvals.Mode = ApprovalModeAuto
	if data, err = yamlutil.Marshal(cfg); err != nil {
		t.Fatal(err)
	}
	var got FestivalConfig
	if err := yaml.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Approvals.Mode != ApprovalModeAuto {
		t.Fatalf("mode lost on save:\n%s", data)
	}
}
