package config

import (
	"os"
	"path/filepath"

	"github.com/Obedience-Corp/fest/internal/errors"
	"github.com/Obedience-Corp/fest/internal/yamlutil"
	"gopkg.in/yaml.v3"
)

const (
	// WorkspaceConfigFileName is the name of the workspace-level config file
	WorkspaceConfigFileName = "config.yaml"
	// DotFestivalDir is the hidden directory containing workspace config
	DotFestivalDir = ".festival"
)

// WorkspaceConfig represents workspace-level configuration in .festival/config.yaml
type WorkspaceConfig struct {
	Version string      `yaml:"version"`
	Agent   AgentConfig `yaml:"agent"`
	Hooks   HooksConfig `yaml:"hooks,omitempty"`

	Approvals ApprovalsConfig `yaml:"approvals,omitempty"`
}

// AgentConfig controls AI agent behavior for the workspace
type AgentConfig struct {
	// StrictMode is a master switch that enables all strict behaviors
	StrictMode bool `yaml:"strict_mode"`
	// DisableSkipMarkers prevents --skip-markers from being used
	DisableSkipMarkers bool `yaml:"disable_skip_markers"`
	// RequireValidation forces validation after all create operations
	RequireValidation bool `yaml:"require_validation"`
	// BlockOnErrors prevents completion if validation has errors
	BlockOnErrors bool `yaml:"block_on_errors"`
	// RequireAutoCommit prevents agents from bypassing promotion/status
	// auto-commit via the --no-commit flag. When true, the flag is rejected
	// and auto-commit runs regardless. Configured in .festival/config.yaml
	// (workspace) or fest.yaml (festival) under agent.require_auto_commit.
	RequireAutoCommit bool `yaml:"require_auto_commit"`
}

const (
	// AutoCommitRequiredMessage is the operator-facing error when --no-commit
	// is rejected because agent.require_auto_commit is enabled.
	AutoCommitRequiredMessage = "--no-commit is not permitted: auto-commit is required by policy"

	// AutoCommitRequiredHint tells the operator how to proceed after
	// --no-commit is rejected. agent.require_auto_commit *enables* the guard;
	// it is not a disable key.
	AutoCommitRequiredHint = "remove --no-commit, or set agent.require_auto_commit: false in .festival/config.yaml / fest.yaml"
)

// LoadWorkspaceConfig loads workspace configuration from .festival/config.yaml
func LoadWorkspaceConfig(festivalsRoot string) (*WorkspaceConfig, error) {
	configPath := filepath.Join(festivalsRoot, DotFestivalDir, WorkspaceConfigFileName)

	// Check if file exists
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		// Return default config if file doesn't exist
		return DefaultWorkspaceConfig(), nil
	}

	// Read file
	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, errors.IO("reading workspace config", err).WithField("path", configPath)
	}

	// Parse YAML
	var cfg WorkspaceConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, errors.Parse("parsing workspace config", err).WithField("path", configPath)
	}

	// Apply defaults for missing values
	applyWorkspaceDefaults(&cfg)

	return &cfg, nil
}

// SaveWorkspaceConfig saves workspace configuration to .festival/config.yaml
func SaveWorkspaceConfig(festivalsRoot string, cfg *WorkspaceConfig) error {
	dotFestivalPath := filepath.Join(festivalsRoot, DotFestivalDir)

	// Ensure .festival directory exists
	if err := os.MkdirAll(dotFestivalPath, dirPermissions); err != nil {
		return errors.IO("creating .festival directory", err).WithField("path", dotFestivalPath)
	}

	configPath := filepath.Join(dotFestivalPath, WorkspaceConfigFileName)

	data, err := workspaceConfigBytes(cfg)
	if err != nil {
		return err
	}

	// Write file
	if err := os.WriteFile(configPath, data, filePermissions); err != nil {
		return errors.IO("writing workspace config", err).WithField("path", configPath)
	}

	return nil
}

// workspaceConfigBytes renders cfg as the bytes of .festival/config.yaml.
func workspaceConfigBytes(cfg *WorkspaceConfig) ([]byte, error) {
	data, err := yamlutil.Marshal(cfg)
	if err != nil {
		return nil, errors.Wrap(err, "marshaling workspace config")
	}

	// Surface the hooks option as a discoverable commented block when none is
	// configured, so users can opt into the approval judge without reading docs.
	if cfg.Hooks.IsZero() {
		data = append(data, commentedHooksPlaceholder()...)
	}
	if cfg.Approvals.Mode == "" {
		data = append(data, commentedApprovalsPlaceholder()...)
	}
	return data, nil
}

// commentedHooksPlaceholder returns a commented-out hooks block appended to
// .festival/config.yaml when no hooks are configured. fest reads this config
// directly, so the hook works without the camp CLI. The example command is
// generic: any tool that speaks the fest.approval.judge/v1 protocol works.
func commentedHooksPlaceholder() []byte {
	return []byte(`
# Approval judge: lets agents pass blocking checkpoints on evidence instead of
# waiting for you. Install the reference judge by running:
#   go install github.com/Obedience-Corp/judge-agent/cmd/judge-agent@latest
# then uncomment the block below.
#
# hooks:
#   definitions:
#     approval_judge:
#       # Command run by 'fest workflow judge' and by 'fest next' at a checkpoint.
#       # It receives the approval request as JSON on stdin and must print a JSON
#       # verdict on stdout (schema fest.approval.judge/v1). Any tool that speaks
#       # the protocol works; swap claude for grok, codex, or fx.
#       command: judge-agent --agent claude
#       timeout: 0
`)
}

func commentedApprovalsPlaceholder() []byte {
	return []byte(`
# Who clears blocking checkpoints: judge (default), human, or auto.
#   judge   the judge checks finished work, you approve decisions
#   human   you approve everything
#   auto    the judge approves everything
#
# approvals:
#   mode: judge
`)
}

// DefaultWorkspaceConfig returns the default workspace configuration
// All agent settings are disabled by default for backward compatibility
func DefaultWorkspaceConfig() *WorkspaceConfig {
	return &WorkspaceConfig{
		Version: "1.0",
		Agent: AgentConfig{
			StrictMode:         false,
			DisableSkipMarkers: false,
			RequireValidation:  false,
			BlockOnErrors:      false,
			RequireAutoCommit:  false,
		},
	}
}

// applyWorkspaceDefaults applies default values to missing configuration fields
func applyWorkspaceDefaults(cfg *WorkspaceConfig) {
	if cfg.Version == "" {
		cfg.Version = "1.0"
	}
	// Agent config fields default to false (zero value) which is correct
}

// EnsureWorkspaceConfig writes the default .festival/config.yaml, with the
// commented hooks placeholder, when the workspace has none. It reports whether
// a file was created and never touches an existing one, which is user-owned.
// 'fest init' and 'fest system update' both call it, so a workspace initialized
// before the scaffold existed gets the file on its next update.
//
// Any entry at the path counts as present, including a symlink whose target
// is missing: os.Stat would report that link as absent and a plain write would
// then create its target, possibly outside the workspace. The file is created
// with O_EXCL, which fails rather than following a link or overwriting
// anything that appears between the check and the write.
func EnsureWorkspaceConfig(festivalsRoot string) (bool, error) {
	dotFestivalPath := filepath.Join(festivalsRoot, DotFestivalDir)
	configPath := filepath.Join(dotFestivalPath, WorkspaceConfigFileName)

	if _, err := os.Lstat(configPath); err == nil {
		return false, nil
	} else if !os.IsNotExist(err) {
		return false, errors.IO("checking workspace config", err).WithField("path", configPath)
	}

	if err := os.MkdirAll(dotFestivalPath, dirPermissions); err != nil {
		return false, errors.IO("creating .festival directory", err).WithField("path", dotFestivalPath)
	}

	data, err := workspaceConfigBytes(DefaultWorkspaceConfig())
	if err != nil {
		return false, err
	}

	f, err := os.OpenFile(configPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, filePermissions)
	if err != nil {
		if os.IsExist(err) {
			return false, nil
		}
		return false, errors.IO("creating workspace config", err).WithField("path", configPath)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return false, errors.IO("writing workspace config", err).WithField("path", configPath)
	}
	if err := f.Close(); err != nil {
		return false, errors.IO("closing workspace config", err).WithField("path", configPath)
	}
	return true, nil
}

// WorkspaceConfigExists reports whether anything occupies the config.yaml path
// in .festival/. It does not follow symlinks, so a dangling link counts as
// present: it is the operator's entry, and EnsureWorkspaceConfig leaves it alone.
func WorkspaceConfigExists(festivalsRoot string) bool {
	configPath := filepath.Join(festivalsRoot, DotFestivalDir, WorkspaceConfigFileName)
	_, err := os.Lstat(configPath)
	return err == nil
}

// LoadEffectiveAgentConfig loads and merges workspace + festival agent configs.
// Missing config files yield defaults (all fields false). Parse or IO errors
// from a config file that exists are returned so callers cannot treat a
// broken policy file as "policy off".
// festivalsRoot is the path to the festivals/ directory (containing .festival/).
// festivalPath is the path to the specific festival directory (containing fest.yaml).
// Either may be empty to skip that layer.
func LoadEffectiveAgentConfig(festivalsRoot, festivalPath string) (*AgentConfig, error) {
	var workspaceAgent *AgentConfig
	var festivalAgent *AgentConfig

	if festivalsRoot != "" {
		workspaceCfg, err := LoadWorkspaceConfig(festivalsRoot)
		if err != nil {
			return nil, err
		}
		if workspaceCfg != nil {
			workspaceAgent = &workspaceCfg.Agent
		}
	}

	if festivalPath != "" {
		festivalCfg, err := LoadFestivalConfig(festivalPath, "")
		if err != nil {
			return nil, err
		}
		if festivalCfg != nil {
			festivalAgent = &festivalCfg.Agent
		}
	}

	return MergeAgentConfig(workspaceAgent, festivalAgent), nil
}

// MergeAgentConfig merges workspace and festival agent configs
// Festival config takes precedence over workspace config
func MergeAgentConfig(workspace, festival *AgentConfig) *AgentConfig {
	if workspace == nil && festival == nil {
		return &AgentConfig{}
	}
	if workspace == nil {
		return festival
	}
	if festival == nil {
		return workspace
	}

	// Start with workspace settings
	merged := &AgentConfig{
		StrictMode:         workspace.StrictMode,
		DisableSkipMarkers: workspace.DisableSkipMarkers,
		RequireValidation:  workspace.RequireValidation,
		BlockOnErrors:      workspace.BlockOnErrors,
		RequireAutoCommit:  workspace.RequireAutoCommit,
	}

	// Festival settings override workspace settings when set to true
	// (more restrictive settings win)
	if festival.StrictMode {
		merged.StrictMode = true
	}
	if festival.DisableSkipMarkers {
		merged.DisableSkipMarkers = true
	}
	if festival.RequireValidation {
		merged.RequireValidation = true
	}
	if festival.BlockOnErrors {
		merged.BlockOnErrors = true
	}
	if festival.RequireAutoCommit {
		merged.RequireAutoCommit = true
	}

	return merged
}

// EffectiveAutoCommit determines whether auto-commit should run after a festival
// status change or promotion. When RequireAutoCommit is set in config, the
// --no-commit flag is rejected and auto-commit runs regardless.
// Returns (shouldCommit, rejected) where rejected is true if --no-commit was
// passed but policy requires auto-commit.
func EffectiveAutoCommit(cfg *AgentConfig, noCommitFlag bool) (shouldCommit bool, rejected bool) {
	if cfg == nil {
		cfg = &AgentConfig{}
	}

	// Policy requires auto-commit — --no-commit is rejected.
	if cfg.RequireAutoCommit {
		return true, noCommitFlag
	}

	// No policy requirement — honor the flag.
	return !noCommitFlag, false
}

// EffectiveSkipMarkers determines if markers should be skipped based on config and flags
func EffectiveSkipMarkers(cfg *AgentConfig, agentMode, skipFlag bool) bool {
	if cfg == nil {
		cfg = &AgentConfig{}
	}

	// Agent mode always processes markers
	if agentMode {
		return false
	}

	// Strict mode always processes markers
	if cfg.StrictMode {
		return false
	}

	// Config can disable skip-markers
	if cfg.DisableSkipMarkers {
		return false
	}

	return skipFlag
}

// ShouldValidate determines if validation should run after creation
func ShouldValidate(cfg *AgentConfig, agentMode bool) bool {
	if cfg == nil {
		cfg = &AgentConfig{}
	}

	// Agent mode always validates
	if agentMode {
		return true
	}

	// Strict mode always validates
	if cfg.StrictMode {
		return true
	}

	return cfg.RequireValidation
}

// ShouldBlockOnErrors determines if errors should block completion
func ShouldBlockOnErrors(cfg *AgentConfig, agentMode bool) bool {
	if cfg == nil {
		cfg = &AgentConfig{}
	}

	// Agent mode always blocks on errors
	if agentMode {
		return true
	}

	// Strict mode always blocks on errors
	if cfg.StrictMode {
		return true
	}

	return cfg.BlockOnErrors
}
