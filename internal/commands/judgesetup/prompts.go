package judgesetup

import (
	"context"

	"github.com/Obedience-Corp/fest/internal/ui/theme"
	"github.com/charmbracelet/huh"
)

// Prompts asks the user questions.
type Prompts interface {
	Confirm(ctx context.Context, title, description string) (bool, error)
	Select(ctx context.Context, title, description string, options []Option) (int, error)
	Input(ctx context.Context, title, description string) (string, error)
}

type formPrompts struct{}

func (formPrompts) Confirm(ctx context.Context, title, description string) (bool, error) {
	answer := true
	err := run(ctx, huh.NewConfirm().Title(title).Description(description).Affirmative("Yes").Negative("No").Value(&answer))
	return answer, err
}

func (formPrompts) Select(ctx context.Context, title, description string, options []Option) (int, error) {
	choices := make([]huh.Option[int], 0, len(options))
	for i, option := range options {
		choices = append(choices, huh.NewOption(option.Label, i))
	}
	var picked int
	err := run(ctx, huh.NewSelect[int]().Title(title).Description(description).Options(choices...).Height(min(len(choices), 12)+3).Value(&picked))
	return picked, err
}

func (formPrompts) Input(ctx context.Context, title, description string) (string, error) {
	var answer string
	err := run(ctx, huh.NewInput().Title(title).Description(description).Value(&answer))
	return answer, err
}

func run(ctx context.Context, field huh.Field) error {
	return theme.RunForm(ctx, huh.NewForm(huh.NewGroup(field)))
}
