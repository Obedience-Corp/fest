// Package judgesetup walks a person through choosing an approval judge, tries
// it once, and saves it to the workspace config.
package judgesetup

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Obedience-Corp/fest/internal/commands/task"
	"github.com/Obedience-Corp/fest/internal/config"
	"github.com/Obedience-Corp/fest/internal/errors"
	"github.com/Obedience-Corp/fest/internal/hooks"
	"github.com/Obedience-Corp/fest/internal/ui"
	"github.com/Obedience-Corp/fest/internal/ui/theme"
	"golang.org/x/term"
)

const declinedFile = "judge-offer-declined"

// Setup holds the parts of the guided setup that touch the machine.
type Setup struct {
	Out     io.Writer
	Tools   Tools
	Prompts Prompts
	// Operator refuses unless a person is at the terminal.
	Operator func(ctx context.Context) error
	// StateDir holds the note that the user said no to the offer.
	StateDir string
}

// New returns a Setup that uses the real terminal and the installed tools.
func New() *Setup {
	return &Setup{
		Out:      os.Stdout,
		Tools:    systemTools{},
		Prompts:  formPrompts{},
		Operator: requireOperator,
		StateDir: config.ConfigDir(),
	}
}

func requireOperator(ctx context.Context) error {
	if !term.IsTerminal(int(os.Stdout.Fd())) || !term.IsTerminal(int(os.Stderr.Fd())) {
		return errors.Validation("setting up an approval judge needs a terminal")
	}
	_, err := task.OperatorGuard(ctx, "setting up an approval judge")
	return err
}

// Offer asks once whether to set up a judge. It stays silent when a judge is
// configured, when the user said no before, and when no person is at the
// terminal. It never fails the command it follows.
func (s *Setup) Offer(ctx context.Context, festivalPath, festivalsRoot string) {
	if festivalsRoot == "" || s.declined() || s.Operator(ctx) != nil {
		return
	}
	if command, err := hooks.ResolveApprovalJudgeCommand(ctx, festivalPath, festivalsRoot); err != nil || command != "" {
		return
	}
	yes, err := s.Prompts.Confirm(ctx, "Set up an approval judge?",
		"A judge is a second AI that checks finished work, so your agent waits for you less often. You still approve the plan. It can be a free local model or an agent you already pay for.")
	if err != nil {
		return
	}
	if !yes {
		s.rememberNo()
		s.say("OK, I won't ask again. To set one up later: %s\n", ui.Accent(hooks.JudgeSetupCommand))
		return
	}
	if err := s.guide(ctx, festivalsRoot); err != nil {
		s.say("%s %s\n", ui.Warning("⚠"), errors.Message(err))
		s.say("No judge was set up. To try again: %s\n", ui.Accent(hooks.JudgeSetupCommand))
	}
}

// Run is the setup command.
func (s *Setup) Run(ctx context.Context, festivalPath, festivalsRoot string) error {
	if err := s.Operator(ctx); err != nil {
		return err
	}
	command, err := hooks.ResolveApprovalJudgeCommand(ctx, festivalPath, festivalsRoot)
	if err != nil {
		return err
	}
	if command != "" {
		s.say("%s An approval judge is already set up: %s\n", ui.Success("✓"), command)
		s.say("To change it, edit hooks.definitions.approval_judge. %s shows which file it is in.\n", ui.Accent("fest hooks list"))
		return nil
	}
	return s.guide(ctx, festivalsRoot)
}

func (s *Setup) guide(ctx context.Context, festivalsRoot string) error {
	for {
		command, err := s.choose(ctx)
		if err != nil {
			if theme.IsCancelled(err) {
				s.say("Nothing was changed.\n")
				return nil
			}
			return err
		}

		s.say("Trying it on a small example: %s\n", command)
		start := time.Now()
		verdict, err := s.try(ctx, command, festivalsRoot)
		if err == nil {
			s.say("%s It answered in %s: %s\n  %s\n", ui.Success("✓"), time.Since(start).Round(time.Second), verdict.Decision, verdict.Reason)
			return s.save(festivalsRoot, command)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}

		s.say("%s That judge didn't work: %v\n", ui.Error("✗"), err)
		again, promptErr := s.Prompts.Confirm(ctx, "Choose another judge?", "Nothing has been saved.")
		if promptErr != nil || !again {
			s.say("Nothing was changed.\n")
			return nil
		}
	}
}

func (s *Setup) save(festivalsRoot, command string) error {
	path, err := config.SetApprovalJudge(festivalsRoot, command)
	if err != nil {
		return err
	}
	s.say("%s Saved to %s\n", ui.Success("✓"), filepath.Join(filepath.Base(festivalsRoot), config.DotFestivalDir, filepath.Base(path)))
	s.say("Your agent now sends finished work to the judge. It still stops for your decisions, such as the plan.\n")
	return nil
}

func (s *Setup) say(format string, args ...any) {
	_, _ = fmt.Fprintf(s.Out, format, args...)
}

func (s *Setup) declined() bool {
	_, err := os.Stat(filepath.Join(s.StateDir, declinedFile))
	return err == nil
}

func (s *Setup) rememberNo() {
	if err := os.MkdirAll(s.StateDir, 0o755); err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(s.StateDir, declinedFile), nil, 0o644)
}

func (s *Setup) choose(ctx context.Context) (string, error) {
	options := s.options(ctx)
	picked, err := s.Prompts.Select(ctx, "Who should check the work?",
		"You can change it later.", options)
	if err != nil {
		return "", err
	}
	option := options[picked]
	if len(option.Models) > 0 {
		if picked, err = s.Prompts.Select(ctx, "Which local model?", "Bigger models usually judge better and take longer. Press / to search.", option.Models); err != nil {
			return "", err
		}
		option = option.Models[picked]
	}
	command := option.Command
	if command == "" {
		if command, err = s.Prompts.Input(ctx, "Judge command", "It gets the request as JSON on stdin and prints a verdict (fest.approval.judge/v1)."); err != nil {
			return "", err
		}
	}
	command = strings.TrimSpace(command)
	if command == "" {
		return "", errors.Validation("no judge command was given")
	}
	if !option.Install {
		return command, nil
	}
	s.say("Installing judge-agent: %s\n", hooks.JudgeInstallCommand)
	binary, err := s.Tools.InstallJudgeAgent(ctx)
	if err != nil {
		return "", errors.Wrap(err, "installing judge-agent")
	}
	return strings.Replace(command, judgeAgent, binary, 1), nil
}
