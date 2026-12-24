package judgesetup

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Obedience-Corp/fest/internal/config"
	"github.com/Obedience-Corp/fest/internal/errors"
	"github.com/Obedience-Corp/fest/internal/ui/theme"
)

const goodVerdict = `{"schema_version":"fest.approval.judge/v1","decision":"approve","reason":"the greeting is there"}`

type fakeTools struct {
	has        []string
	models     []Model
	answers    map[string]string
	installErr error
	judged     []string
	sawWork    bool
}

func (f *fakeTools) Has(name string) bool                { return slices.Contains(f.has, name) }
func (f *fakeTools) LocalModels(context.Context) []Model { return f.models }
func (f *fakeTools) InstallJudgeAgent(context.Context) (string, error) {
	return "/go/bin/judge-agent", f.installErr
}
func (f *fakeTools) Judge(_ context.Context, command, _ string, request []byte) ([]byte, error) {
	f.judged = append(f.judged, command)
	_, rest, _ := bytes.Cut(request, []byte(`"phase_path":"`))
	phase, _, _ := bytes.Cut(rest, []byte(`"`))
	_, err := os.Stat(filepath.Join(string(phase), "results", "greeting.md"))
	f.sawWork = err == nil
	answer, ok := f.answers[command]
	if !ok {
		return nil, errors.New("model not found")
	}
	return []byte(answer), nil
}

type fakePrompts struct {
	confirms []bool
	picks    []string
	input    string
	cancel   bool
	asked    int
}

func (f *fakePrompts) Confirm(context.Context, string, string) (bool, error) {
	f.asked++
	if len(f.confirms) == 0 {
		return false, theme.ErrUserCancelled
	}
	answer := f.confirms[0]
	f.confirms = f.confirms[1:]
	return answer, nil
}

func (f *fakePrompts) Select(_ context.Context, _, _ string, options []Option) (int, error) {
	f.asked++
	if f.cancel {
		return 0, theme.ErrUserCancelled
	}
	i := slices.IndexFunc(options, func(o Option) bool { return strings.Contains(o.Label, f.picks[0]) })
	f.picks = f.picks[1:]
	return i, nil
}

func (f *fakePrompts) Input(context.Context, string, string) (string, error) { return f.input, nil }

func newSetup(t *testing.T, tools *fakeTools, prompts *fakePrompts) (*Setup, *bytes.Buffer, string) {
	t.Helper()
	t.Setenv("FEST_CONFIG_DIR", t.TempDir())
	var out bytes.Buffer
	return &Setup{
		Out: &out, Tools: tools, Prompts: prompts, StateDir: t.TempDir(),
		Operator: func(context.Context) error { return nil },
	}, &out, t.TempDir()
}

func savedJudge(t *testing.T, root string) string {
	t.Helper()
	cfg, err := config.LoadWorkspaceConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Hooks.Definitions["approval_judge"].Command
}

func TestSetupSavesAJudgeThatAnswers(t *testing.T) {
	const command = "ob judge --provider ollama --model qwen3:8b"
	tools := &fakeTools{has: []string{"ob"}, models: []Model{{"big:30b", "20 GB"}, {"qwen3:8b", "5 GB"}}, answers: map[string]string{command: goodVerdict}}
	s, out, root := newSetup(t, tools, &fakePrompts{picks: []string{"local model", "qwen3:8b"}})
	if err := s.Run(t.Context(), "", root); err != nil {
		t.Fatal(err)
	}
	if got := savedJudge(t, root); got != command {
		t.Fatalf("saved %q\n%s", got, out)
	}
	if !tools.sawWork {
		t.Fatal("the judge was not given the example work")
	}
}

func TestTheProvenModelIsOfferedFirst(t *testing.T) {
	tools := &fakeTools{has: []string{"ob"}, models: []Model{{"big:30b", "20 GB"}, {provenModel, "5 GB"}}}
	s, _, _ := newSetup(t, tools, &fakePrompts{})
	if got := s.options(t.Context())[0].Models[0].Label; got != provenModel+"  5 GB" {
		t.Fatalf("first model = %q", got)
	}
}

func TestSetupDoesNotSaveAJudgeThatFails(t *testing.T) {
	for name, answer := range map[string]string{
		"not json":      "sure, looks good",
		"wrong format":  `{"decision":"approve","reason":"ok"}`,
		"odd decision":  `{"schema_version":"fest.approval.judge/v1","decision":"maybe","reason":"ok"}`,
		"without cause": `{"schema_version":"fest.approval.judge/v1","decision":"approve","reason":" "}`,
	} {
		t.Run(name, func(t *testing.T) {
			tools := &fakeTools{has: []string{"ob"}, answers: map[string]string{"ob judge": answer}}
			s, out, root := newSetup(t, tools, &fakePrompts{picks: []string{"Obey"}, confirms: []bool{false}})
			if err := s.Run(t.Context(), "", root); err != nil {
				t.Fatal(err)
			}
			if got := savedJudge(t, root); got != "" || !strings.Contains(out.String(), "didn't work") {
				t.Fatalf("saved %q\n%s", got, out)
			}
		})
	}
}

func TestSetupLetsYouPickAgainAfterAFailure(t *testing.T) {
	tools := &fakeTools{has: []string{"ob"}, models: []Model{{"tiny", "1 GB"}}, answers: map[string]string{"ob judge": goodVerdict}}
	s, _, root := newSetup(t, tools, &fakePrompts{picks: []string{"local model", "tiny", "Obey"}, confirms: []bool{true}})
	if err := s.Run(t.Context(), "", root); err != nil {
		t.Fatal(err)
	}
	if got := savedJudge(t, root); got != "ob judge" || len(tools.judged) != 2 {
		t.Fatalf("saved %q after %v", got, tools.judged)
	}
}

func TestSetupInstallsJudgeAgentWhenPicked(t *testing.T) {
	const command = "/go/bin/judge-agent --agent claude"
	tools := &fakeTools{has: []string{"go", "claude"}, answers: map[string]string{command: goodVerdict}}
	s, _, root := newSetup(t, tools, &fakePrompts{picks: []string{"Claude Code"}})
	if err := s.Run(t.Context(), "", root); err != nil {
		t.Fatal(err)
	}
	if got := savedJudge(t, root); got != command {
		t.Fatalf("saved %q", got)
	}
}

func TestSetupKeepsAConfiguredJudge(t *testing.T) {
	prompts := &fakePrompts{}
	s, _, root := newSetup(t, &fakeTools{}, prompts)
	if _, err := config.SetApprovalJudge(root, "mine"); err != nil {
		t.Fatal(err)
	}
	if err := s.Run(t.Context(), "", root); err != nil {
		t.Fatal(err)
	}
	s.Offer(t.Context(), "", root)
	if prompts.asked != 0 || savedJudge(t, root) != "mine" {
		t.Fatalf("asked %d times, judge %q", prompts.asked, savedJudge(t, root))
	}
}

func TestSetupCancelledChangesNothing(t *testing.T) {
	s, _, root := newSetup(t, &fakeTools{}, &fakePrompts{cancel: true})
	if err := s.Run(t.Context(), "", root); err != nil {
		t.Fatal(err)
	}
	if config.WorkspaceConfigExists(root) {
		t.Fatal("a config file was written")
	}
}

func TestOfferRemembersNo(t *testing.T) {
	prompts := &fakePrompts{confirms: []bool{false, true}}
	s, _, root := newSetup(t, &fakeTools{}, prompts)
	s.Offer(t.Context(), "", root)
	s.Offer(t.Context(), "", root)
	if prompts.asked != 1 {
		t.Fatalf("asked %d times, want once", prompts.asked)
	}
}

func TestNobodyAtTheTerminalIsNeverAsked(t *testing.T) {
	prompts := &fakePrompts{confirms: []bool{true}}
	s, out, root := newSetup(t, &fakeTools{}, prompts)
	s.Operator = func(context.Context) error { return errors.New("no terminal") }
	s.Offer(t.Context(), "", root)
	if err := s.Run(t.Context(), "", root); err == nil {
		t.Fatal("the setup must refuse")
	}
	if prompts.asked != 0 || out.Len() != 0 {
		t.Fatalf("asked %d times, printed %q", prompts.asked, out)
	}
}

func TestParseModelsSkipsTheHeaderAndEmbeddings(t *testing.T) {
	got := parseModels("NAME ID SIZE MODIFIED\nqwen3:8b abc 5.2 GB now\nnomic-embed-text:latest def 1 GB now\n\n")
	if !slices.Equal(got, []Model{{"qwen3:8b", "5.2 GB"}}) {
		t.Fatalf("got %v", got)
	}
}
