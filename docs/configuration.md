# Fest Configuration Guide

This document describes all available configuration options for fest.

## Configuration File Location

fest stores its configuration at:

```
~/.obey/fest/config.json
```

You can override this location by setting the `FEST_CONFIG_DIR` environment variable:

```bash
export FEST_CONFIG_DIR=/path/to/custom/config
```

## Managing Configuration

### Interactive TUI

The recommended way to manage configuration is through the interactive TUI:

```bash
fest system config
```

This opens a menu-driven interface where you can:

- Navigate categories with arrow keys or j/k
- Press Enter to select a category
- Press Esc to go back
- Modify settings through forms

### View Current Configuration

Display the current configuration as JSON:

```bash
fest system config --show
```

### Reset to Defaults

Within the TUI, select "Reset to Defaults" to restore all settings to their default values.

## Configuration Categories

### Behavior Settings

Controls how fest behaves during operations.

| Setting | Type | Default | Description |
|---------|------|---------|-------------|
| `auto_backup` | bool | `false` | Automatically backup files before updates |
| `interactive` | bool | `true` | Prompt for confirmations during operations |
| `use_color` | bool | `true` | Enable colored output (respects `NO_COLOR` env) |
| `verbose` | bool | `false` | Show detailed operation information |
| `editor` | string | `""` | Preferred editor for wizard fill (empty = `$EDITOR` or `vim`) |
| `editor_mode` | string | `"buffer"` | Editor window mode: `buffer`, `tab`, `split`, `hsplit` |
| `editor_flags` | []string | `null` | Custom editor flags (overrides mode) |

### Network Settings

Controls network behavior for template sync operations.

| Setting | Type | Default | Description |
|---------|------|---------|-------------|
| `timeout` | int | `30` | HTTP request timeout in seconds |
| `retry_count` | int | `3` | Number of retry attempts for failed requests |
| `retry_delay` | int | `1` | Delay between retry attempts in seconds |

### TUI Settings

Controls terminal user interface behavior.

| Setting | Type | Default | Description |
|---------|------|---------|-------------|
| `vim_mode` | bool | `false` | Enable vim-style keybindings (j/k navigation) |
| `expand_inputs` | bool | `true` | Auto-expand text areas as content grows |
| `max_input_height` | int | `10` | Maximum lines for expandable text areas |
| `theme` | string | `"adaptive"` | Color theme: `adaptive`, `light`, `dark`, `high-contrast` |

### Repository Settings

Controls where fest fetches methodology templates from.

| Setting | Type | Default | Description |
|---------|------|---------|-------------|
| `url` | string | `"https://github.com/Obedience-Corp/fest"` | GitHub repository URL |
| `branch` | string | `"main"` | Git branch to sync from |
| `path` | string | `"methodology/festivals"` | Path within repository to methodology files |

### Local Path Settings

Controls local file paths for caching and backups.

| Setting | Type | Default | Description |
|---------|------|---------|-------------|
| `cache_dir` | string | `"~/.obey/fest/cache"` | Directory for cached template downloads |
| `backup_dir` | string | `".fest-backup"` | Directory for file backups (relative to workspace) |
| `checksum_file` | string | `".fest-checksums.json"` | File for tracking template checksums |

## Lifecycle Hooks

Hooks are named commands bound to festival lifecycle events (task/sequence/phase
complete, gate approve). Definitions can be declared at three layers; the most
specific layer wins **by hook name** (whole definition replace).

| Layer | File | Format |
| --- | --- | --- |
| Machine | `~/.obey/fest/config.json` (or `$FEST_CONFIG_DIR/config.json`) | JSON |
| Festivals | `festivals/.festival/config.yaml` | YAML |
| Festival | `fest.yaml` | YAML |

Default at every layer is **empty** (no hooks run until declared).

### Definition schema

```yaml
hooks:
  enabled: true
  levels:
    phase: true
    sequence: true
    task: true
  definitions:
    approval_judge:
      command: judge-agent --agent claude   # required
      fail: closed        # closed (default) | open
      timeout: 0          # 0 = no deadline (the approval_judge default)
      enabled: true
```

Machine-layer JSON uses the same fields under a top-level `"hooks"` object.

`timeout` defaults to 120s for hooks generally, but `approval_judge` defaults to
no deadline because judges call an LLM and a timeout fails closed.

### Set up an approval judge

```bash
fest hooks judge
```

Run it in a terminal. It asks which judge to use, tries it on a small example,
and adds it to `festivals/.festival/config.yaml`. The judge can be a local model
through Obey, or an agent you already pay for. fest offers this once, after
`fest init` or your first approval.

### Inspect

```bash
fest hooks list
fest hooks list --json
```

Full guide: [docs/concepts/hooks.md](concepts/hooks.md). Judge orientation contract:
[docs/concepts/hook-evidence-contract.md](concepts/hook-evidence-contract.md).

## Approvals

`approvals.mode` decides who clears a festival's blocking checkpoints. Set it for
every festival in `festivals/.festival/config.yaml`, or for one festival in its
`fest.yaml`. The festival's own value wins, whether it is stricter or looser.

```yaml
approvals:
  mode: auto   # human | judge | auto
```

| Mode | `artifact_review` | `operator_attestation` |
| --- | --- | --- |
| `judge` (default) | The approval judge, or a person if none is configured | A person |
| `auto` | The approval judge | The approval judge |
| `human` | A person | A person |

- `auto` needs an [approval judge](#lifecycle-hooks). Without one, checkpoints
  still wait for a person, and `fest next` says so.
- Under `auto`, a rejection still blocks the step until the work is fixed and
  resubmitted with `fest workflow judge`.
- Steps marked `approval: human-required` need a person in every mode.
- An unknown mode, or a config file that cannot be read, stops checkpoints with
  an error.

`fest workflow status` shows the mode and the file that set it.

## Environment Variables

fest respects the following environment variables:

| Variable | Description |
|----------|-------------|
| `FEST_CONFIG_DIR` | Override the default configuration directory |
| `NO_COLOR` | Disable colored output (any value disables color) |
| `EDITOR` | Fallback editor if `editor` config is not set |
| `FESTIVAL_NO_UPDATE_CHECK` | Set to `1` to turn off the Festival suite update notice |

## Festival Suite Update Notice

A fest binary from a Festival release mentions a newer suite release once,
on stderr, after a human command such as `fest status` or `fest list`:

```text
⚠ notice: Festival suite update available (0.3.20 → 0.3.24)
  run: festival update
```

The latest release comes from github.com/Obedience-Corp/festival and is cached
for 24 hours in `~/.obey/update-check/suite.json`, which camp shares. Each
release is announced once. The notice never appears on stdout, when stdout or
stderr is not a terminal (so `$(fest go --print)` and `fgo` stay quiet), in CI,
inside an agent session, with `--json`, `--agent`, or `--print`, or for `fest next`,
completion, help, and `fest version`. A fest built outside a
Festival release (`go install`, `just build`) never checks. Run
`fest version --check` to ask directly; fest never updates itself.

## Example Configuration

```json
{
  "version": "1.0.0",
  "repository": {
    "url": "https://github.com/Obedience-Corp/fest",
    "branch": "main",
    "path": "methodology/festivals"
  },
  "local": {
    "cache_dir": "/home/user/.obey/fest/cache",
    "backup_dir": ".fest-backup",
    "checksum_file": ".fest-checksums.json"
  },
  "behavior": {
    "auto_backup": false,
    "interactive": true,
    "use_color": true,
    "verbose": false,
    "editor": "nvim",
    "editor_mode": "buffer",
    "editor_flags": null
  },
  "network": {
    "timeout": 30,
    "retry_count": 3,
    "retry_delay": 1
  },
  "tui": {
    "vim_mode": true,
    "expand_inputs": true,
    "max_input_height": 10,
    "theme": "adaptive"
  },
  "hooks": {
    "enabled": true,
    "definitions": {
      "lint": {
        "command": "just lint",
        "fail": "open",
        "timeout": "60s"
      }
    }
  },
  "last_sync": "2025-01-22T10:30:00Z"
}
```

## Theme Options

| Theme | Description |
|-------|-------------|
| `adaptive` | Auto-detects light/dark terminal background (default) |
| `light` | Optimized colors for light terminal backgrounds |
| `dark` | Optimized colors for dark terminal backgrounds |
| `high-contrast` | Maximum visibility for any background |

## Editor Mode Options

| Mode | Description |
|------|-------------|
| `buffer` | Open in clean single window (default) |
| `tab` | Open in new tab |
| `split` | Open in vertical split |
| `hsplit` | Open in horizontal split |
