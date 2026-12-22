# Configuration

ccrider can be configured via files in `~/.config/ccrider/`.

## Config Files

### Session directories

ccrider imports from every directory where a provider may have written sessions. It reads the same settings the agent does:

| Provider | Directories |
| --- | --- |
| Claude Code | `~/.claude/projects/`, `$CLAUDE_CONFIG_DIR/projects/`, and `~/.claude-<name>/projects/` (accounts run side by side) |
| Codex CLI | `~/.codex/sessions/` and `$CODEX_HOME/sessions/` |
| Pi | `~/.pi/agent/sessions/`, `$PI_CODING_AGENT_DIR/sessions/`, `"sessionDir"` in the agent directory's `settings.json`, and `$PI_CODING_AGENT_SESSION_DIR` |

All of a provider's directories that exist are read, not only the one the agent writes to now: sessions written before a setting changed stay where they were. A directory reached through more than one of these paths, such as a link, is read once. A session found in more than one directory is imported from its most recently modified file.

ccrider sees an environment variable only when it is set in ccrider's own environment, for example exported in your shell profile. A variable set only for the agent, in an alias or wrapper script, isn't visible to ccrider or to the MCP server your agent starts. Pi's `settings.json` is read directly, so a `sessionDir` set there is found either way. A relative `sessionDir` is ignored, since Pi resolves it against each run's working directory, and so is Pi's `--session-dir` flag, which ccrider can't see.

Pi sessions are searchable, listed, served through MCP, and resumed with `pi --session <id>`; forked resumes use `pi --fork <id>`.

Antigravity CLI sessions are imported from `~/.gemini/antigravity-cli/brain/` when that directory exists. ccrider indexes each canonical `transcript.jsonl` and resumes it with `agy --conversation <id>`. Antigravity forks interactively after resuming with `/fork`.

Antigravity IDE and desktop app conversations are imported from `~/.gemini/antigravity-ide/brain/` and `~/.gemini/antigravity/brain/` under the providers `antigravity-ide` and `antigravity-desktop`. `agy` cannot open conversations from either store, so ccrider indexes them for search and browsing and offers no resume command for them.

Rovo CLI import is disabled by default. Set `rovo_enabled = true` in `~/.config/ccrider/config.toml` to import from `~/.rovo/sessions/`. The CLI, TUI and background MCP server read this setting on each sync. ccrider reads paired `metadata.json` and `session_context.json` files under UUID directories. It skips links, inconsistent IDs or workspaces, and incomplete pairs. Size limits are 256 KiB for metadata and 64 MiB for context.

The local database stores the ID, workspace, title, timestamps, file information and filtered messages. Only user prompts that match the recorded `prompts` list and subsequent assistant text are indexed. Tool calls, tool results, reasoning, system messages and unmatched user context are excluded. Visible messages and titles can still include sensitive information. MCP clients can read imported conversations. Setting `rovo_enabled = false` stops future imports and leaves existing records searchable. A valid updated snapshot replaces previous messages, while removing or corrupting the source keeps the last successful import.

Amp cloud import is an explicit privacy opt-in. Set `amp_enabled = true` in `config.toml` and install/authenticate the `amp` CLI. ccrider uses `amp threads list` for change detection, exports only new or changed threads, and resumes with `amp threads continue <id>`. Enabling it downloads searchable thread text into the local SQLite database. MCP requests never refresh cloud sources and only use cached Amp data.

### config.toml

Main configuration file for global settings.

`amp_enabled` and `rovo_enabled` are booleans and default to `false`.

**Location**: `~/.config/ccrider/config.toml`

**Example**:

```toml
# Opt in to local Rovo CLI session import
# rovo_enabled = true

# Additional flags to pass to every claude --resume command
claude_flags = ["--dangerously-skip-permissions"]

# Additional flags to pass to every codex resume command
# (placed before the subcommand: codex <flags> resume <id>)
# codex_flags = ["--dangerously-bypass-approvals-and-sandbox"]

# Additional flags to pass to every copilot --resume command
# copilot_flags = []

# Additional flags to pass to every opencode --session command
# opencode_flags = []

# Additional flags to pass to every pi --session/--fork command
# pi_flags = []
```

### resume_prompt.txt

Custom template for session resume prompts (uses Mustache syntax).

**Location**: `~/.config/ccrider/resume_prompt.txt`

See [RESUME_PROMPT.md](RESUME_PROMPT.md) for details.

### terminal_command.txt

Custom command for spawning terminal windows.

**Location**: `~/.config/ccrider/terminal_command.txt`

**Example**:

```bash
osascript -e 'tell application "iTerm" to create window with default profile command "cd {cwd} && {command}"'
```

Template variables:

- `{cwd}` - Working directory
- `{command}` - Command to execute

## Configuration Options

### claude_flags / codex_flags / copilot_flags / opencode_flags / pi_flags

**Type**: array of strings
**Default**: `[]`
**File**: `config.toml`

Extra flags injected into every resume command ccrider builds for that provider — the TUI launch (`r`), copy-to-clipboard (`c`), write-to-file (`w`), new-terminal (`o`), `debug-prompt`, and the `resume_command` field in MCP tool responses.

Each provider's flags go where its CLI expects global options:

| Key              | Resulting command                   |
| ---------------- | ----------------------------------- |
| `claude_flags`   | `claude <flags> --resume <id>`      |
| `codex_flags`    | `codex <flags> resume <id>`         |
| `copilot_flags`  | `copilot <flags> --resume=<id>`     |
| `opencode_flags` | `opencode <flags> --session <id>`   |
| `pi_flags`       | `pi <flags> --session <id>`         |

Codex flags are placed **before** the subcommand (`codex [OPTIONS] <COMMAND>`); codex rejects global options after it. Forking keeps the same placement (`codex <flags> fork <id>`, `claude <flags> --resume <id> --fork-session`, `opencode <flags> --session <id> --fork`, `pi <flags> --fork <id>`).

**WARNING**: Flags like `--dangerously-skip-permissions` (Claude) and `--dangerously-bypass-approvals-and-sandbox` (Codex) bypass safety checks. Only configure them in trusted, personal environments.

**Example config**:

```toml
# ~/.config/ccrider/config.toml
amp_enabled = true
claude_flags = ["--dangerously-skip-permissions"]
codex_flags = ["--dangerously-bypass-approvals-and-sandbox"]
# copilot_flags = []
# opencode_flags = []
# pi_flags = []
```

## Configuration Loading Order

1. Load default values
2. Load `config.toml` if present
3. Load `resume_prompt.txt` if present
4. Load `terminal_command.txt` if present

Later values override earlier ones.

## Creating Config Directory

```bash
mkdir -p ~/.config/ccrider
```

## Example Configurations

### Minimal (defaults only)

No config files needed - ccrider works out of the box.

### Custom Resume Prompt

```bash
# ~/.config/ccrider/resume_prompt.txt
Back in session from {{time_since}}.
{{#different_directory}}
Started in: {{last_cwd}}
{{/different_directory}}

Check git status before continuing.
```

### Personal Dev Machine (skip permission prompts on resume)

```toml
# ~/.config/ccrider/config.toml
claude_flags = ["--dangerously-skip-permissions"]
codex_flags = ["--dangerously-bypass-approvals-and-sandbox"]
```

### Custom Terminal (iTerm2)

```bash
# ~/.config/ccrider/terminal_command.txt
osascript -e 'tell application "iTerm" to create window with default profile command "cd {cwd} && {command}"'
```
