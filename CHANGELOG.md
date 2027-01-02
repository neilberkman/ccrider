# Changelog

## [1.33.0] - 2027-01-01

### Changed

- **MCP search and the recent list leave out automated sessions** ([#93](https://github.com/neilberkman/ccrider/pull/93)) — `claude -p`, Agent SDK and `codex exec` runs, and Codex sub-agents, which the TUI already hides. On a machine that runs many agents they filled about a quarter of `search_sessions` results and most of `list_recent_sessions`, and were almost never opened. A `hidden_note` says how many were left out, and `include_headless` brings them back. A search by `current_session_id` or `anchor_phrase` still finds an automated session
- **Codex approval checks rank last in search** ([#93](https://github.com/neilberkman/ccrider/pull/93)) — each starts with a copy of the conversation that asked for approval, so it matched whatever that conversation did. `sort:recent` still goes by date

## [1.32.0] - 2026-12-29

### Added

- **Continue a session in another agent** ([#91](https://github.com/neilberkman/ccrider/pull/91)) — press `R` in a session to pick Claude Code, Codex CLI, GitHub Copilot CLI, OpenCode, Pi or Antigravity CLI. The agent the session came from resumes it; any other starts a new session where you last worked, with a prompt telling it where to read the conversation, to sum up where the work stands and to wait. The original is left as it was. `r` still resumes at once, and opens the list for sessions that can't be resumed from a terminal, such as Antigravity IDE's. Amp and Rovo CLI sessions can move to another agent, but not the reverse. Thanks to @penguinboi

### Fixed

- **The resume prompt no longer says "inactive for 9 hours ago"** ([#92](https://github.com/neilberkman/ccrider/pull/92)) — it now says the session "was last active 9 hours ago". Custom prompts are unaffected. Thanks to @penguinboi

## [1.31.0] - 2026-12-26

### Changed

- **Code blocks stand out in the session view** ([#90](https://github.com/neilberkman/ccrider/pull/90), [#73](https://github.com/neilberkman/ccrider/issues/73)) — a bar runs down the side of fenced code, in place of the fence lines, and code keeps its spacing instead of wrapping at spaces. Thanks to @Evidlo for the mockup

## [1.30.0] - 2026-12-26

### Changed

- **MCP tools read current data on every call** ([#89](https://github.com/neilberkman/ccrider/pull/89)) — since 1.17.0 they accepted a sync up to 30 seconds old, and after waiting 10 seconds for a newer one served old data without saying so. `get_session_messages` now reads the session's own file each time, and the other tools wait for a sync that started after the call. When that takes more than 20 seconds, the result carries a `stale_warning` with the age of the last sync. Servers already running keep the old behaviour until their session restarts
- **Sync is faster** ([#89](https://github.com/neilberkman/ccrider/pull/89)) — it reads every agent's sessions at the same time and lists each one's files once. On a history of 38,581 sessions, a routine sync went from about 3 s to 0.8 s

### Fixed

- **`context_size` counts messages** ([#89](https://github.com/neilberkman/ccrider/pull/89)) — `get_session_messages` applied it to sequence numbers, which have gaps, so `around_sequence` could leave out the very next message. Results now also say how many messages lie before and after (`messages_before`, `messages_after`), and a result cut to size keeps the message asked about
- **A server killed during a sync no longer blocks the others** ([#89](https://github.com/neilberkman/ccrider/pull/89)) — it kept the shared sync lock for up to a minute
- **A session with no recorded file time no longer stops its agent's sessions from syncing** ([#89](https://github.com/neilberkman/ccrider/pull/89))

## [1.29.0] - 2026-12-26

### Changed

- **Tool output is laid out for reading and cut short** ([#88](https://github.com/neilberkman/ccrider/pull/88)) — the session view printed it whole under "System", often a screenful of raw JSON. It is now headed "Tool result" and shows its first three lines, and `t` shows or hides the rest. JSON is laid out with a field per line, nested values indented, strings decoded with their line breaks, and empty fields left out. A search inside the session still finds hidden output and opens what it matches. Markdown export labels it `TOOL RESULT` and keeps the raw text

## [1.28.0] - 2026-12-25

### Changed

- **Messages from other sessions show who sent them** ([#86](https://github.com/neilberkman/ccrider/pull/86)) — a message from another Claude session or agent was headed "User". The session view now heads it `Message from` and the session's name, and shows only the message, without the note telling the receiving agent how far to trust it
- **The `/loop` skill's instructions and image placeholders are headed "System"** ([#86](https://github.com/neilberkman/ccrider/pull/86)) — a `/loop` you type is still yours. Markdown export labels these and messages from other sessions `SYSTEM`, and `role:user` search and first-prompt titles leave them out

### Fixed

- **Sessions holding very long words open without freezing** ([#87](https://github.com/neilberkman/ccrider/pull/87)) — text with no spaces, such as minified JSON, took time that grew with the square of its length to wrap. One session with 6,707 messages froze the TUI for 25 seconds when opened, and now opens in 1

## [1.27.0] - 2026-12-25

### Changed

- **"User" no longer covers text the agent's harness added** ([#85](https://github.com/neilberkman/ccrider/pull/85)) — Claude Code stores background-task notifications, system reminders and slash-command output as user messages, and the session view headed them "User". A task notification now shows its summary, dimmed, with a subagent's result or a monitor's event under it and without the IDs, paths and token counts. Other harness text is headed "System". Markdown export labels all of these `SYSTEM` and keeps their full text

### Fixed

- **Blank lines at the end of a message no longer widen the gap below it** ([#85](https://github.com/neilberkman/ccrider/pull/85)) in the session view

## [1.26.0] - 2026-12-25

### Added

- **Ctrl+r lists TUI search results newest first** ([#84](https://github.com/neilberkman/ccrider/pull/84)) — and pressing it again goes back to best match first. Newest first is the `sort:recent` order: sessions with a message holding every word, newest first. The search runs again at once, and a `sort:` in the query still decides. The status line says when results are newest first, and the shortcut line names the other order

### Fixed

- **A `sort:` still being typed shows a hint** ([#84](https://github.com/neilberkman/ccrider/pull/84)) — when typing paused on `sort:r`, TUI search stopped on an error. It now shows `sort: needs recent (or relevance)`, as `role:` does

## [1.25.0] - 2026-12-24

### Changed

- **Search ranks by relevance** ([#80](https://github.com/neilberkman/ccrider/pull/80)) — any of your words can match, so a session is found even when they are spread over several messages, and messages with more of them, and rarer ones, rank first. Common English words such as `the` or `what` are left out, and a `"quoted phrase"` must match as written. A session's best three matches decide its place, and among sessions that match about as well, recent ones come first, while a strong old match still beats a weak new one. Before, every word had to be in one message, only the newest 1,000 matching messages counted, and sessions were ranked by how many of those they had. On Marrow's public benchmark the right session now comes first for 70% of recall-eval's 240 questions instead of 45%, and is in the top five for 89% instead of 65%. `sort:recent` (`--sort recent`, or the MCP tool's `sort`) keeps the old matching, every word in one message, and lists sessions newest first. This applies to TUI search, `ccrider search` and the MCP server
- **The session list lines up in columns** ([#78](https://github.com/neilberkman/ccrider/pull/78), [#73](https://github.com/neilberkman/ccrider/issues/73)) — each session takes two lines: the agent in a fixed column, the summary and how long ago it was active, then its folder and message count, with `here` for the folder you started ccrider in and `LIVE` for a running agent. Moving the cursor no longer shifts text, green means only `LIVE`, and an 80×24 terminal shows 11 sessions instead of 7. Thanks to @Evidlo for the mockups
- **The session view reads as a conversation** ([#79](https://github.com/neilberkman/ccrider/pull/79)) — the session's title and one line of details, then each message's role and age on one line and its text indented under it, wrapped to the window. Resizing the window reflows the conversation, and the shortcuts take one line
- **Search results use the session list's columns** ([#83](https://github.com/neilberkman/ccrider/pull/83)) — with up to three snippets under each session, every word the search matched highlighted, and the selected result kept on screen

### Fixed

- **Filters no longer lose matches** ([#80](https://github.com/neilberkman/ccrider/pull/80)) — provider, project, session and date filters applied after the newest 1,000 matches were picked, so newer matches elsewhere could crowd out the ones asked for. They now apply first
- **Match counts are complete** ([#80](https://github.com/neilberkman/ccrider/pull/80)) — TUI search and the MCP server's `match_count` counted only the three matches shown
- **Message headings have colour on dark terminals** ([#77](https://github.com/neilberkman/ccrider/pull/77)) — the user, assistant and system headings were uncoloured there
- **Only sessions in the current folder are marked** ([#77](https://github.com/neilberkman/ccrider/pull/77)) — a session in `/work/app-old` counted as in `/work/app`
- **The session view titles a session without a summary** ([#79](https://github.com/neilberkman/ccrider/pull/79)) — it showed the session ID; it now uses the first prompt, as the list does, and Markdown export keeps that title on one line
- **Shortcut hints name the right keys** ([#77](https://github.com/neilberkman/ccrider/pull/77)) — `q` goes back from the session view rather than quitting, and search moves with Ctrl+n and Ctrl+p
- **The MCP registry and bundle listings name Rovo CLI** ([#81](https://github.com/neilberkman/ccrider/pull/81))

## [1.24.1] - 2026-12-23

1.24.0 was tagged but never published: its release build could not get a macOS runner. Its changes are in this release.

### Added

- **Rovo CLI sessions** ([#72](https://github.com/neilberkman/ccrider/pull/72)) — set `rovo_enabled = true` in `~/.config/ccrider/config.toml` to import Atlassian Rovo CLI conversations from `~/.rovo/sessions/`. They show up in the TUI, `ccrider list`, search and the MCP server under the provider `rovo`, and resume with `rovo run --restore <uuid>` in the recorded workspace. Only the prompts you typed and the agent's text replies are stored: tool calls and output, reasoning, system messages and context Rovo adds to a prompt are left out. A conversation that changes replaces its stored copy. The MCP server reads the setting on every background sync, so it needs no restart. Import is off by default. Thanks to @sraizada42

### Fixed

- **Searching some non-English text no longer crashes ccrider** ([#74](https://github.com/neilberkman/ccrider/pull/74)) — searching `STRAẞE` when a result or message contained `straße`, or `İ` against `i`, crashed TUI search and in-session search, because lower-casing changes how many bytes those characters take. A search view narrower than seven columns crashed on a long folder path. Matches are now found by character, and every place that shortens text (search results, the sync status line, the recovery prompt, summaries and `ccrider summarize --verbose`) cuts on whole characters, so long non-ASCII text no longer ends in a broken character. Thanks to @kolinabir

### Changed

- **Releases are built on Linux** ([#75](https://github.com/neilberkman/ccrider/pull/75)) — the release workflow ran on macOS runners, which GitHub could not provide for 1.24.0. ccrider is pure Go, so every platform's binaries, the macOS universal binary in the `.mcpb` bundle, the Linux packages and the Homebrew cask now come from a Linux runner

## [1.23.1] - 2026-12-19

### Changed

- **Releases are built with Go 1.26.12** ([#71](https://github.com/neilberkman/ccrider/pull/71)) — they were built with Go 1.26.0, and `govulncheck` found 31 known vulnerabilities in the parts of its standard library that ccrider calls. It now finds none. Building from source still requires Go 1.26 or later
- **Dependency updates** ([#71](https://github.com/neilberkman/ccrider/pull/71)) — mcp-go v1.10.0, which includes the fix for an advisory in v1.5.0 ([GO-2026-6911](https://pkg.go.dev/vuln/GO-2026-6911)), modernc.org/sqlite v1.64.0, bubbletea v1.3.11, the AWS SDK used for Bedrock summaries and langchaingo v0.1.18

## [1.23.0] - 2026-12-19

### Added

- **The TUI hides `codex exec` runs and Codex sub-agents** ([#65](https://github.com/neilberkman/ccrider/pull/65)) — they now count as headless sessions, like `claude -p` runs, so they no longer fill the session list or TUI search. A Codex sub-agent's transcript starts with a copy of its parent's conversation, so each one was listed under the parent's first prompt and looked like a session you had started. Press `a` to show or hide them. The first sync after upgrading reads how each existing Codex session was started from the beginning of its rollout file, so sessions whose files have been deleted stay visible. `ccrider list`, `ccrider search` and the MCP server still return every session. Thanks to @penguinboi

## [1.22.0] - 2026-12-14

### Added

- **Sessions in configured directories are imported** ([#70](https://github.com/neilberkman/ccrider/pull/70), [#69](https://github.com/neilberkman/ccrider/issues/69)) — sync read only each agent's default directory. It now also reads where the agent's settings point: `CLAUDE_CONFIG_DIR` and `~/.claude-<name>` for Claude Code, `CODEX_HOME` for Codex, and `PI_CODING_AGENT_DIR`, `PI_CODING_AGENT_SESSION_DIR` and the `sessionDir` setting for Pi. Every one of these directories that exists is read, so sessions written before a setting changed are still found. A directory reached by several paths, such as a link, is read once, and a session found in two directories is imported from its newer file. Stored sessions are untouched and nothing is re-imported. `watch` finds transcripts in the same directories. See [Session directories](docs/CONFIGURATION.md#session-directories)

### Fixed

- **A copied Pi session ID can be looked up** ([#70](https://github.com/neilberkman/ccrider/pull/70)) — the TUI copies a Pi session's ID as the UUID at the end of its file name, but ccrider matched a bare UUID only after a `-`, as in Codex rollout names, so `ccrider` commands and MCP tools couldn't find the session by it

## [1.21.0] - 2026-12-12

### Added

- **Copy a session's ID from the TUI** ([#68](https://github.com/neilberkman/ccrider/pull/68)) — press `y` in the session list or a session's detail view, or `Ctrl+y` on a search result, to put the session's ID on the clipboard. A Codex session's ID is copied as the UUID at the end of its rollout name, which ccrider accepts wherever it takes a session ID. The key hints line confirms the copy until the next key press, and the TUI stays open. Without a usable clipboard, the ID is shown so it can be copied by hand

## [1.20.2] - 2026-12-07

### Fixed

- **Background sync uses far less CPU** ([#67](https://github.com/neilberkman/ccrider/pull/67)) — since 1.17.0 the MCP server syncs every 30 seconds, and each pass re-read much more than had changed. While one Antigravity conversation was being written, every Antigravity transcript was parsed again. A Claude Code transcript that grew was hashed and parsed from its first byte, however large it was. Sync now parses only the Antigravity transcripts that changed, and continues a Claude Code transcript from where its last parse stopped. On a 5.2 GB database with live sessions, a pass went from about 4.6 CPU-seconds to about 0.5, and a pass over a growing 429 MB Claude Code transcript from 1.9 CPU-seconds to 0.05. Stored sessions are untouched and nothing is re-imported; each transcript is read in full once more, the next time it changes. An MCP server keeps running the version it started with until its session reconnects ccrider or restarts

## [1.20.1] - 2026-12-05

### Fixed

- **Tool output no longer clutters search** ([#66](https://github.com/neilberkman/ccrider/pull/66)) — whether a tool's output was indexed depended on how Claude Code wrote it. Output from Bash, Read, Grep and Edit was left out, but MCP tool output was indexed, including ccrider's own search results, so a search could match the session that ran an earlier search instead of the one that holds the answer. Sessions synced from now on index a tool's output only when it is a subagent's report, and not the receipt a background agent returns at launch. Text typed beside a tool result is now kept. Tool output that earlier versions stored stays as it is: nothing is deleted or re-imported. Transcripts synced from now on don't show MCP tool output
- **Sync stores every new message of a growing session** ([#66](https://github.com/neilberkman/ccrider/pull/66)) — sync skipped the first messages of a changed file, as many as it had counted at the previous sync. When the parser changed which messages carry text, that count no longer lined up with the file, and new messages could fall inside the skipped part and never be stored. Sync now recognises stored messages by id and never changes a stored row

## [1.20.0] - 2026-11-29

### Added

- **Search by role: your prompts or the agent's replies** ([#64](https://github.com/neilberkman/ccrider/pull/64)) — add `role:user` (or `role:me`) to a search to match only what you typed, or `role:assistant` (or `role:agent`) for the agent's replies, e.g. `role:me worktree after:yesterday`. It works in TUI search and `ccrider search` queries, as `ccrider search --role`, and as the `role` parameter of the MCP server's `search_sessions`. Your prompts leave out what agents store as user messages but you didn't write: Claude Code's tool results (command output, file contents) and text the harness inserts, such as background-task notifications, interrupt markers, compaction summaries and slash-command output. Session titles use the same rule, so they skip that text too

### Fixed

- **Closing the database releases the file** ([#63](https://github.com/neilberkman/ccrider/pull/63)) — a query whose time limit expired inside a transaction was rolled back in the background, and closing the database could return before that rollback let go of the file. On Windows the file then couldn't be deleted or replaced right away. Closing now waits until every connection has closed

### Documentation

- The README's `ccrider search` examples used `--project` and `--after` flags, which don't exist. They now show the query syntax: `project:`, `after:`, `before:` and `role:`

## [1.19.3] - 2026-11-27

### Fixed

- **TUI search rows name the agent** ([#62](https://github.com/neilberkman/ccrider/pull/62)) — search results start with `[codex]`, `[antigravity]` and so on, as the session list does. Runs of the same brief by different agents had identical rows
- **Sessions that start with a slash command get a real title** ([#62](https://github.com/neilberkman/ccrider/pull/62)) — the title fell back to Claude Code's notice "The command below was run directly in Claude Code…". It now skips Claude Code's records of slash commands and uses the first real prompt
- **Sessions with no user message get a title** ([#62](https://github.com/neilberkman/ccrider/pull/62)) — an agent run that only reported back showed `[No summary]`. It is now titled with its first assistant message

## [1.19.2] - 2026-11-27

### Fixed

- **Searching for a common word is fast** ([#61](https://github.com/neilberkman/ccrider/pull/61)) — search built a text snippet for every match before keeping the newest 1,000, so a word with many matches took seconds: "work", with 116k matches, took 13 s and now takes under 1 s. This applies to `ccrider search`, TUI search and the MCP server. Matches with the same timestamp are now ordered consistently
- **`today`, `yesterday` and `tomorrow` mean the start of that day** ([#61](https://github.com/neilberkman/ccrider/pull/61)) — `after:today` meant "after right now" and found nothing, and `yesterday` meant exactly 24 hours ago. Both now count from midnight local time
- **TUI search shows what it is doing** ([#61](https://github.com/neilberkman/ccrider/pull/61)) — a search that found nothing showed "Type to search (minimum 2 characters)", and a search still running showed the previous screen. It now shows "No results found" and "Searching…", and Enter waits for the results instead of opening one from the previous query. Results listed by a date or project filter alone no longer show "(0 matches)"

## [1.19.1] - 2026-11-27

### Fixed

- **Typing in TUI search cancels the search it replaces** ([#57](https://github.com/neilberkman/ccrider/pull/57)) — live search waits for typing to pause, but a search started on a short prefix kept running, and the database runs one query at a time, so the search for the finished query waited behind it. Typing again now cancels the running search, and so do esc and quitting. With a pause after the first two characters of a 10-character query, results arrived in about 0.7 s instead of 1.5–3.8 s. Thanks to @penguinboi

## [1.19.0] - 2026-11-27

### Added

- **The TUI footer counts hidden headless sessions** ([#58](https://github.com/neilberkman/ccrider/pull/58)) — while headless sessions are hidden, the footer reads `a show headless (1161 hidden)`. The count covers every session the other filters allow, including ones past the list's newest 1,000. Thanks to @penguinboi
- **`7d`, `2w` and `last-week` in date filters** ([#60](https://github.com/neilberkman/ccrider/pull/60)) — the date filter documentation listed these, but they didn't parse, and the filter was dropped, so `after:7d` searched every session. They now mean that many days or weeks ago. Thanks to @penguinboi

### Fixed

- **MCP search date filters accept plain dates** ([#59](https://github.com/neilberkman/ccrider/pull/59)) — `search_sessions` documents `after_date` and `before_date` as dates like `2025-01-01`, but only full RFC3339 timestamps worked. A plain `before_date` returned no sessions, and a plain `after_date` was ignored. Both now accept `YYYY-MM-DD`, `YYYY-MM-DDTHH:MM:SS` (UTC) and RFC3339, and any other value is an error instead of a silently dropped filter. Thanks to @penguinboi
- **Search match snippets stay on one line** ([#56](https://github.com/neilberkman/ccrider/pull/56)) — `ccrider search` printed snippets with their line breaks, and TUI search cut each snippet at its first newline, which hid a match that came after one. Both now show the whole snippet on one line. Thanks to @penguinboi

## [1.18.1] - 2026-11-26

### Changed

- **Listings name every supported agent** ([#55](https://github.com/neilberkman/ccrider/pull/55)) — the MCP registry entry and the `.mcpb` bundle described ccrider as covering Claude Code, Codex and Amp. They now also name GitHub Copilot CLI, OpenCode, Pi and Antigravity, and the bundle's keywords include them
- **MCP setup for Codex CLI** ([#55](https://github.com/neilberkman/ccrider/pull/55)) — the README and `ccrider serve-mcp --help` showed setup for Claude Code and Claude Desktop only. Both now show `codex mcp add ccrider -- $(which ccrider) serve-mcp` and the equivalent `~/.codex/config.toml` entry

## [1.18.0] - 2026-11-26

### Changed

- **Search results show each session's first prompt** ([#48](https://github.com/neilberkman/ccrider/pull/48)) — search titled sessions with their stored summary only, so a session without an LLM summary showed `[No summary]` in `ccrider search` and a match snippet in TUI search. Search now falls back to the session's first prompt, as the session list does. Every interface (the TUI list and search, `ccrider list`, `ccrider search` and the MCP server) cleans titles the same way: it drops a leading wrapper tag such as `<pasted_content>`, collapses the title to one line and caps its length with `…`, so a pasted document no longer spills across dozens of lines. A new index on messages keeps search as fast as before; it is built once, the first time a database is opened (about 2.5 s for a million messages). Thanks to @penguinboi
- **TUI search hides headless sessions along with the list** ([#49](https://github.com/neilberkman/ccrider/pull/49)) — while the list hides `claude -p` and Agent SDK sessions, TUI search leaves them out too. They are excluded before the match limit, so they cannot crowd out other results. The result count says when they are hidden; press esc, then `a`, to show them. `ccrider search` and the MCP server still search every session. Thanks to @penguinboi
- **TUI search waits for typing to pause** ([#54](https://github.com/neilberkman/ccrider/pull/54)) — live search ran a query on every keystroke, and because the database runs one query at a time, the search for the finished query waited behind one for every prefix. It now runs 250 ms after typing pauses. In the PR's measurements, results for a 10-character query arrived in about 1 s instead of 6.6–8.8 s. Thanks to @penguinboi

## [1.17.0] - 2026-11-25

### Changed

- **The MCP server syncs in the background** ([#52](https://github.com/neilberkman/ccrider/pull/52)) — tools no longer run a full sync of every provider before answering, which took 19–42 s per call and was repeated by every server. Each server syncs when it starts and every 30 seconds, without delaying `initialize`, and the servers on a machine share the work through a lease in the database: one syncs at a time, and a server skips its turn when another one synced within the last 30 seconds. A tool answers at once when the last sync started within 30 seconds, and otherwise waits up to 10 seconds before serving what is already imported. An `anchor_phrase` search that finds nothing still waits for a fresh sync, so a phrase said moments ago is found. In a test with five servers on a real database, `search_sessions` went from about 18 s to 0.3 s. Full syncs from `ccrider sync` and the TUI are recorded so servers don't repeat them, and a provider that fails no longer stops the rest of a background sync
- **Antigravity is read only when its files change** ([#52](https://github.com/neilberkman/ccrider/pull/52)) — every sync parsed every Antigravity conversation. Sync now records a fingerprint of the files it reads (sizes and modification times) and skips Antigravity when none changed, and parsing checks each conversation's transcript path instead of walking every artifact under `brain/`. A `ccrider sync` with nothing new went from 4.9 s to 0.6 s on a store of 1,050 conversations. `ccrider sync --force` still reads everything

### Fixed

- **The CLI progress bar fits the terminal** ([#50](https://github.com/neilberkman/ccrider/pull/50)) — the bar line was about 139 columns wide, so on a narrower terminal every update left a row behind and the output read as a run-on stream. It is now sized to the terminal and follows resizes. The label shrinks first, multi-line labels stay on one line, and each redraw clears what a longer label left behind
- **Antigravity project paths stay put** ([#53](https://github.com/neilberkman/ccrider/pull/53)) — Antigravity's workspace cache lists a conversation resumed from a second directory under both, and its project path (and resume command) changed between syncs depending on read order. It now resolves through Antigravity's per-conversation records, and falls back to a fixed choice when they name no workspace
- **Random anchor phrases always have four words** ([#51](https://github.com/neilberkman/ccrider/pull/51)) — four diceware words contain a hyphen (`drop-down`, `felt-tip`, `t-shirt`, `yo-yo`), so about 0.2% of session anchors and minted phrases split into five parts. Those words are now redrawn

## [1.16.0] - 2026-11-25

### Added

- **The TUI hides headless sessions** ([#47](https://github.com/neilberkman/ccrider/pull/47)) — sessions started by `claude -p` or the Agent SDKs no longer fill the session list. On a machine that runs scripts or cron jobs through `claude -p`, they can make up most of it. Press `a` to show or hide them; the footer shows which. Claude Code records how each session was started (an `entrypoint` of `sdk-cli`, `sdk-ts` or `sdk-py` for headless runs), and ccrider now stores it. The first sync after upgrading reads it from the start of each existing transcript, so sessions whose transcripts have been deleted stay visible. `ccrider list`, search and the MCP server still return every session. Thanks to @penguinboi

## [1.15.3] - 2026-11-22

### Fixed

- **MCP `list_open_sessions` stays within response token limits** — session summaries (which fall back to the first user message and can be tens of kilobytes for pasted prompts) are now whitespace-normalized and capped, and `list_open_sessions` enforces the 9k-token response budget. When many sessions are open, summaries are compacted starting with the most-idle sessions so recently active ones keep fuller summaries; if still over budget, the most-idle sessions are omitted first with truncation metadata. `search_sessions` and `list_recent_sessions` also cap per-session summaries so a single oversized prompt cannot push other results out of the response

## [1.15.2] - 2026-11-16

### Fixed

- **Compressed Codex history imports** ([#40](https://github.com/neilberkman/ccrider/issues/40), [#45](https://github.com/neilberkman/ccrider/pull/45)) — Codex archives older rollouts as `.jsonl.zst`; sync now discovers and streams them instead of silently skipping them. Plain files take precedence when both forms exist, session and message IDs survive compression changes, and resume metadata backfills read compressed files too
- **Large Amp threads refresh successfully** ([#42](https://github.com/neilberkman/ccrider/pull/42)) — exports now have a three-minute deadline instead of sharing the 30-second limit for list pages. Large threads that previously timed out on every sync can refresh, while caller cancellation and the overall sync timeout still apply. Thanks to @oliver-kriska

## [1.15.1] - 2026-11-11

### Fixed

- **The MCP server reports ccrider's version** — `serverInfo.version` in the `initialize` response was always `1.0.0`; it is now the release version, or `dev` for a source build

### Changed

- **Dependency updates** ([#43](https://github.com/neilberkman/ccrider/pull/43)) — modernc.org/sqlite v1.62.0 (SQLite stays 3.54.1), bubbles v1.0.0, the AWS SDK used for Bedrock summaries, langchaingo v0.1.15 and cobra v1.10.2
- **modernc.org/libc stays on the release modernc.org/sqlite is built against** — v1.80.1 for sqlite v1.62.0. modernc supports only that pairing, and `go get -u` moves libc past it, so CI and releases now fail when the two differ
- **GitHub release notes come from this changelog** — they used to list commit subjects, which left out dependency and documentation changes. A release whose version has no entry here fails before anything is published
- **Release tooling** — GitHub Actions on Node 24 and GoReleaser v2.20.1. The Homebrew cask now declares `zap :not_required`

## [1.15.0] - 2026-10-31

### Added

- **Transcript watches** — `wait_for_session` can follow a Claude Code or Codex session across harnesses, with no cooperation from it, until the session finishes a turn, writes a message, or writes a message containing a phrase. Turn ends report an outcome (`completed`, `failed`, `refused` or `interrupted`) read from each harness's own records; Codex turns also carry the final message. Arming reports whether the target is running, and a turn already running reports its end. Rewritten, truncated or replaced transcripts and corrupt records return a `gap` with a fresh cursor instead of silently skipping events, and a Codex thread is followed when it moves to another rollout file. `turn_end` needs an interactive Claude Code session, since headless sessions don't record turn ends
- **Cross-session signals: `wait_for_session` and `send_session_signal`** — one agent session can wait for another to report back, across harnesses. The waiter arms a watch and gets a channel and a cursor, the other session posts to the channel, and the waiter's next call returns the signal. Waits return as soon as a signal arrives or after `max_wait_seconds` (default 20, which fits every known client's tool timeout) with a cursor to continue from, so nothing is lost between calls. Events carry stable ids for deduplication. Signals are kept 7 days; a watch that falls further behind is told so with `cursor_expired` instead of silently missing signals. Idempotency keys make retries safe and reject a reused key with a different body. At most 8 waits run at once per server, so other tools stay responsive
- **`ccrider wait` and `ccrider signal`** — the same from a shell. `ccrider wait arm <session> --until turn_end` or `ccrider wait arm --signal --mint-channel` prints a cursor; `ccrider wait <cursor>` blocks until an event (exit 0), timeout (exit 2) or a gap or expired cursor (exit 3), and `--follow` streams results as JSON lines. Suited to agents that can run a background command and resume when it exits

### Changed

- **mcp-go v1.5.0** — upgraded from v0.41.1. Tool calls are now cancelled when the client cancels them or disconnects, instead of running to completion
- **modernc.org/sqlite v1.61.1** — upgraded from v1.40.0. With v1.40.0, a query cut off by its context's deadline left its connection open after the database was closed. A wait ends that way at every timeout, so the open file handles accumulated, and on Windows the database file stayed locked. Building from source requires Go 1.26 or later

## [1.14.1] - 2026-10-26

### Fixed

- **OpenCode sync on Windows** ([#38](https://github.com/neilberkman/ccrider/issues/38)) — Windows database paths now produce valid SQLite file URLs, fixing the misleading "SQL logic error: out of memory (1)" that prevented imports. Relative paths and filenames containing spaces, percent signs, or other escaped characters work too
- **Incremental sync on Windows** — skips the inode/device backfill that Windows cannot populate, so the "one-time optimization" no longer forces a full re-import on every sync. Change detection continues to use file size, modification time, and content hashes

## [1.14.0] - 2026-10-22

### Added

- **Saved session anchors and `list_session_anchors`** ([#35](https://github.com/neilberkman/ccrider/issues/35), [#37](https://github.com/neilberkman/ccrider/pull/37)) — generated anchors are now saved in the local database, so agents can list them without keeping a separate record of each phrase. The new MCP tool returns labels, creation times, matching sessions, and resume commands, with project/provider/session filters and pagination. Anchors appear in the unfiltered list immediately, even before their phrase is indexed; transcript matching has no date cutoff. Saved anchors survive restarts and message reimports
- **Descriptive anchor labels and direct session binding** — `generate_session_anchor` accepts an optional `label` supplied by the calling agent, producing a readable tag such as `add-rest-endpoint-a12bc34de56f` without another LLM service. Supplying a known `session_id` attaches the bookmark immediately; otherwise the existing workflow of saying the phrase in the conversation still works. Calling the tool without arguments continues to generate four random words

### Changed

- **Anchor generation now saves a local bookmark** — the MCP tool is annotated as a write. Only anchors generated after this update enter the registry; older generated phrases and manually written tags remain searchable as conversation text. Copied phrases can match multiple sessions, while an explicit session binding takes precedence
- **Anchor documentation explains context recovery and historical searches** ([#36](https://github.com/neilberkman/ccrider/pull/36)) — documents the one-hour default for `anchor_phrase` searches and how to find older tags with `query` and `exact_match`
- **CI and releases use macOS 15 runners** — replaces the deprecated macOS 14 image to avoid its retirement and reduced runner availability

### Fixed

- **Codex sub-agent sessions resume through their root thread** — Codex refuses `codex resume` on a multi-agent v2 sub-agent ("cannot resume an unloaded multi-agent v2 sub-agent through its parent; resume the parent first"), so the resume command ccrider showed for these sessions failed. ccrider now reads the root thread from the sub-agent's `session_meta` and resumes that instead, in the MCP `resume_command`, `debug-prompt`, and the TUI's resume, copy and open-in-terminal actions. Resuming the root reopens the sub-agent with it. Fork still copies the sub-agent itself, since `codex fork` accepts it. v1 sub-agents, guardian reviews and `/review` sessions resume directly as before. Sessions already in the database are backfilled on the next sync by reading only each file's first line, so existing transcripts are not re-imported

## [1.13.0] - 2026-10-05

### Added

- **`ccrider summarize` supports OpenAI, local models, and ChatGPT plans** ([#29](https://github.com/neilberkman/ccrider/issues/29)) — two new providers. `--provider openai` talks to OpenAI (`OPENAI_API_KEY`) or any OpenAI-compatible server through `--base-url` / `OPENAI_BASE_URL`: Ollama, LM Studio, llama.cpp, vLLM, LocalAI. A local server needs no API key, so session text never leaves the machine. `--provider codex` runs `codex exec` with the Codex CLI's login, so a ChatGPT plan's included usage pays for summaries instead of API billing. It runs ephemeral (no Codex session files for ccrider to index), read-only, and without the user's Codex hooks, MCP servers, or rules. The anthropic provider also accepts a base URL (`--base-url`, `ANTHROPIC_BASE_URL`) for Anthropic-compatible servers. New `config.toml` keys: `llm_model` and `llm_base_url`, which apply only to the provider `llm_provider` names. Reasoning that local models return inline as `<think>…</think>` is stripped before parsing

### Fixed

- **OpenCode v2 sessions import** ([#28](https://github.com/neilberkman/ccrider/issues/28)) — OpenCode's v2 runtime writes conversations to `session_message` instead of the `message`/`part` tables ccrider read, so its sessions were skipped as empty. OpenCode 2.0 (the `@opencode-ai/cli` preview, `opencode2`) also moves sessions to a new `session_v2` table, and a database it creates from scratch has no v1 tables at all, so ccrider found no sessions. ccrider now reads sessions from both `session` and `session_v2`, and each session's messages from whichever table holds them: user prompts, assistant text, tool output and errors, `!` shell commands, and compaction summaries. v1 history stays where it was, since upgrading OpenCode doesn't move it. Resume commands still use `opencode --session`, which can't open OpenCode 2.0 sessions yet
- **`ccrider sync` works without Claude Code installed** — a missing `~/.claude/projects` aborted the whole sync, so a machine that only runs OpenCode, Codex or another agent imported nothing. Claude Code is now skipped when its directory is missing, like every other provider
- **`ccrider ps` and `list_open_sessions` pair each process with its own session** — a process with no session id in its command line was matched to the most recent session in its working directory, so every such process in one directory showed the same session, usually the newest one. Matching now reads the session each agent records as its own: Claude Code's per-process registry (`<config dir>/sessions/<pid>.json`, across `~/.claude` and `~/.claude-*` config directories, crediting a background session's entry to its pty host) and the thread locks Codex holds in `~/.codex/thread-writer-locks`. These rows report `match: "declared"` and follow `/clear` and in-session resumes, which the command line does not. The working-directory fallback now gives each session to at most one process and picks the session started soonest after the process, letting newer processes choose first
- **`summarize --help` names the right default model** — it said `claude-3-haiku`, but the default has been Claude Haiku 4.5 (`claude-haiku-4-5-20251001`)
- **Helper processes are no longer listed as sessions** — `claude daemon` and the ChatGPT app's `codex sandbox` helpers were listed as live sessions

## [1.12.0] - 2026-10-02

### Added

- **Antigravity IDE and desktop app sessions** ([#26](https://github.com/neilberkman/ccrider/issues/26)) — ccrider now also indexes conversations from `~/.gemini/antigravity-ide/brain/` and `~/.gemini/antigravity/brain/`, under the providers `antigravity-ide` and `antigravity-desktop`. `agy --conversation` cannot open conversations from either store, so these sessions are searchable and browsable but offer no resume, fork, or copy-command action; MCP returns a comment in `resume_command` saying where the conversation continues
- **More Antigravity sessions get a project path** — besides the CLI's own index files, ccrider reads workspaces from Antigravity's `conversation_summaries.db` and, for the IDE, from each conversation's own database

### Changed

- **Homebrew install is now a cask** — GoReleaser deprecated formula publishing (`brews`), so `neilberkman/tap/ccrider` now publishes as a cask. `brew install neilberkman/tap/ccrider` is unchanged for new installs. Existing formula installs migrate on `brew update` if the cask is trusted; otherwise run `brew uninstall --formula ccrider && brew trust --cask neilberkman/tap/ccrider && brew install --cask neilberkman/tap/ccrider`

## [1.11.1] - 2026-08-25

### Fixed

- **`ccrider ps` no longer panics part-way through its listing** — a session summary with no whitespace in its first 44 characters, such as a long path or URL, crashed the command after most of its output had already printed. Display truncation treated the "no word break found" sentinel as a valid cut position whenever the column was narrower than 50 characters. Truncation is now safe at any width, including zero, and never splits a multi-byte character

## [1.11.0] - 2026-08-13

### Added

- **`ccrider ps` — list open/idle sessions** ([#25](https://github.com/neilberkman/ccrider/issues/25)) — lists coding agent sessions that currently have a live process attached, grouped by project, with idle times and the TTYs each session is open in (one row per session even when it's open in several windows). Matching is tiered: a session id in the process command line is exact; otherwise the process working directory is matched against session project paths; agent processes matching nothing are listed as unknown rather than dropped
- **Live badge in the TUI** — sessions with a running process show a ● marker in the list
- **Liveness over MCP** — a new `list_open_sessions` tool returns the same grouped view, and `search_sessions`, `list_recent_sessions`, and `get_session_messages` results now carry `live`/`live_tty` fields so agents can tell a session is already open before suggesting its `resume_command`. One process scan per request via a short-TTL cache; if the scan fails the fields are omitted (absent means unknown, not "not live")

### Fixed

- **Session summaries no longer surface Claude Code's "Caveat:" preamble** — the first-user-message fallback skips it, in session lists and everywhere else summaries appear

## [1.10.0] - 2026-08-11

### Added

- **`--sync-timeout` flag** — `ccrider sync` bounds each remote provider's sync at 10 minutes by default (`0` disables); the TUI applies the same core default. The lifetime policy and local-providers-first ordering live in core (`SyncSources`), so every interface behaves identically
- **Deferred session reporting** — when a sync is interrupted (timeout or Ctrl-C), sessions that were not reached are reported as deferred work with a bounded ID sample rather than as per-session failures, in the CLI, the TUI (in-app status view), and `SyncAll` consumers. Unchanged sessions count as skipped, not deferred, so the numbers reflect real pending work

### Fixed

- **Amp sync scales to large accounts** — thread listing and per-thread exports no longer share a fixed two-minute budget that stopped healthy initial syncs partway and reported every untouched thread as a failure. Each amp command keeps its 30-second deadline; a per-source timeout expiring during thread listing degrades to a skip-with-warning instead of failing the whole sync
- **Interrupted syncs report accurately** — a fully completed import is no longer reported as a failure when cancellation lands just after the last session commits, and malformed refs (missing id/revision) are reported as permanent failures rather than retryable deferred work
- **Amp subprocess cleanup is bounded** — a finite wait delay with a JSON-completeness guard, so a forked child holding the output pipe can neither hang the sync nor smuggle truncated output through as success
- **TUI sync feedback** — warnings and deferral notices render in the TUI itself instead of vanishing under the alternate screen, progress is provider-scoped (no more backwards-jumping totals), and the post-sync session reload is asynchronous so the UI no longer freezes on large databases

Thanks to @oliver-kriska for the entire release ([#24](https://github.com/neilberkman/ccrider/pull/24))

## [1.9.0] - 2026-08-05

### Added

- **Official MCP registry listing** — ccrider is published to the official MCP registry (registry.modelcontextprotocol.io) as `io.github.neilberkman/ccrider` on every release, so MCP clients and registry aggregators (Glama, PulseMCP, mcp.so) can discover it
- **MCPB bundle** — each release now ships `ccrider_<version>.mcpb`, a one-file MCP bundle installable directly by MCPB-capable clients (e.g. Claude Desktop). It carries a macOS universal binary plus linux and windows amd64 binaries and selects the right one per platform; linux/windows arm64 users should install via the existing packages instead

## [1.8.0] - 2026-08-04

### Added

- **Sessions resolve by bare UUID everywhere** — providers whose primary keys embed a UUID in a longer ID (codex's `rollout-<timestamp>-<uuid>`) can now be addressed by the bare UUID alone in every interface: `view`, `export`, the TUI, and MCP `get_session_messages`. Resolution lives in core (`ResolveSessionID`): exact match wins, otherwise the input matches a full ID ending with `-<input>`; an ambiguous suffix is reported with the candidates rather than silently picking one
- **CLI search results include the session ID** — output previously showed summary, project, and match counts but no ID, so there was no way to go from a search hit to `view`/`export` without a second `list` pass. MCP search already included it

### Fixed

- **MCP `get_session_messages` errors on unknown session IDs** — an unknown ID previously returned `{"total_count": 0, "messages": null}` with success shape, indistinguishable from a real-but-empty session. Core `GetSessionMessages` now returns "session not found", which MCP surfaces as an explicit tool error
- **Resume commands use the canonical session ID** — a session looked up by bare UUID previously produced a `resume_command` embedding the bare UUID, which the provider CLI could not resume; the command is now built from the stored full ID

## [1.7.0] - 2026-07-27

### Added

- **Amp thread support** — ccrider indexes threads from your authenticated Amp account through the Amp CLI, covering active and archived threads, and participates in sync, search, list, export, TUI, and MCP workflows with `[amp]` provider tags and `--provider amp` filtering. Sync is incremental: a lightweight thread listing detects changes and only new or changed threads are exported. Both current and legacy Amp export schemas are supported
- **Amp resume support** — resumes with `amp threads continue <thread-id>`. Because Amp threads are addressed globally rather than by directory, ccrider resumes in the recorded project directory when it exists on this machine and falls back to the current directory when the thread came from an orb or another machine
- **`amp_enabled` config option** — Amp is cloud-backed, so importing it downloads thread text into the local database. The integration is off by default and requires `amp_enabled = true` in `~/.config/ccrider/config.toml`. MCP request syncs never contact Amp; they search Amp data already cached by an earlier CLI or TUI sync

### Changed

- **Sync respects cancellation** — Ctrl-C during a sync now stops promptly instead of running to completion, and remote imports carry bounded deadlines
- **Import failures are reported per session** — the importer returns structured per-session outcomes instead of printing warnings from the core, so each interface renders them in its own voice, and progress accounts for failed units rather than stalling

### Fixed

- **A failed session no longer breaks MCP queries** — an incomplete or timed-out background sync is logged and the request is served from cached data, instead of failing the tool call outright
- **One-time inode migration ignores providers that have no session files** — cloud-backed and database-backed providers no longer skew the check that decides whether a backfill is needed

## [1.6.2] - 2026-07-27

### Fixed

- **Sync no longer re-reads unchanged sessions** — a transcript whose content was unchanged but whose recorded timestamp had drifted (an in-place rewrite, a restore, a cloud-drive resync) was fully re-read and re-hashed on every sync, forever. The cheap timestamp/size check now re-arms once the hash proves the file unchanged. On a store of ~3700 Codex transcripts this cut a routine sync from 26 seconds to 29 milliseconds
- **Progress bar tracks the whole sync** — the bar only advanced on imports, so a routine sync that skips 98% of files sat at 0% for its entire run and looked hung. Skipped and unreadable files now advance it too
- **Completion line reports real imports** — `Completed: Imported N sessions` printed the total file count rather than the number actually imported, claiming every file was imported when almost none were

## [1.6.1] - 2026-07-16

### Changed

- **Sync output keeps stdout clean** — all sync progress and status messages now write to stderr, and when output is not a terminal the animated progress bar is replaced with plain one-line-per-10% updates, so cron jobs and CI logs no longer fill with redraw frames
- **Piped bare invocation prints help** — `ccrider | ...` with stdout redirected shows help text instead of failing with a TTY error
- Root help now links to the GitHub issues page

### Fixed

- **Errors print once and cleanly** — runtime failures no longer print the error twice or dump the full usage block after it
- **Unknown session IDs report a human-readable error** — `session not found: <id>` instead of leaking `sql: no rows in result set`

## [1.6.0] - 2026-07-10

### Added

- **Antigravity CLI session support** — indexes canonical Antigravity transcripts from `~/.gemini/antigravity-cli/brain/`, preserving workspace associations from its local history index and avoiding collisions from shared `transcript.jsonl` filenames. Antigravity sessions participate in sync, search, list, TUI, and MCP workflows with `[antigravity]` provider tags and `--provider antigravity` filtering
- **Antigravity resume support** — ccrider resumes Antigravity CLI sessions with `agy --conversation <id>`. Because Antigravity only branches interactively with `/fork`, the TUI omits its direct fork shortcut for those sessions

## [1.5.1] - 2026-07-04

### Changed

- **Provider-neutral session display** — TUI and CLI list output now tag Claude sessions with `[claude]` just like Codex, Copilot, OpenCode, and Pi. TUI help/title text, sync output, MCP/export help, and resume prompt docs now describe coding agents/providers instead of treating Claude Code as the baseline

## [1.5.0] - 2026-07-02

### Added

- **Pi session support** — indexes Pi sessions from `~/.pi/agent/sessions/` alongside Claude Code, Codex CLI, GitHub Copilot CLI, and OpenCode. Pi sessions participate in sync, search, list, TUI, MCP, and resume workflows with `[pi]` provider tags and `--provider pi` filtering
- **Pi resume support** — ccrider resumes Pi sessions with `pi --session <id>`, forks with `pi --fork <id>`, appends resume prompts positionally, and supports optional `pi_flags` in `config.toml`

### Changed

- **Provider registry** — provider metadata, resume binary lookup, resume specs, config flag lookup, source hints, and help-text provider lists now derive from a single core registry instead of scattered switch statements
- **Shared JSONL parser utilities** — Claude, Codex, Copilot, OpenCode, and Pi parsers now share the JSONL read loop, deterministic UUID helper, first-user summary fallback, and text item extraction helpers

### Fixed

- **TUI shortcut toolbar positioning** — list and detail views now size their scrollable areas so the keyboard shortcut toolbar stays anchored to the final terminal line. The session list also uses `lipgloss.JoinVertical` to avoid manual newline trimming that could leave extra gaps. Thanks @Evidlo

## [1.4.0] - 2026-06-28

### Added

- **OpenCode session support** — indexes OpenCode sessions from `~/.local/share/opencode/opencode*.db` alongside Claude Code, Codex CLI, and GitHub Copilot CLI. OpenCode sessions participate in normal sync, search, list, TUI, and MCP workflows, with `[opencode]` provider tags and `--provider opencode` filtering
- **OpenCode resume support** — ccrider can now resume OpenCode sessions with `opencode --session <id>`, including forked resumes via `--fork` and prompt prefill via `--prompt`. `opencode_flags` in `config.toml` works the same way as the existing per-provider resume flags
- **OpenCode SQLite parser** — new `pkg/opencodesessions` parser reads the current OpenCode DB schema directly, handles text/tool/subtask/file parts, and uses content hashes for incremental sync instead of shared DB mtimes

### Fixed

- **Optional provider failures no longer abort full sync** — OpenCode schema/read errors are reported as warnings and skipped, so a future upstream DB change cannot block Claude/Codex/Copilot imports
- **Resume prompt shell quoting is shared across provider launch paths** — temp-file prompt substitution is now quoted consistently for Claude and generic agent commands

## [1.3.2] - 2026-06-19

### Fixed

- **Session sort no longer counts non-message events as activity** — `updated_at` was computed as the max timestamp across *every* parsed transcript line, including `pr-link`, `file-history-snapshot`, `queue-operation`, and `summary` entries that carry a timestamp but aren't conversation. A PR-link stamped days after the last real message would float a stale session to the top of the last-active sort (this affected ~35% of a large session corpus). `created_at`/`updated_at` are now derived only from `user`/`assistant` turns. Run `ccrider sync --force` once to recompute existing rows
- **Help screen (`?`) is readable on any terminal theme** — the help text rendered through a single dim-gray style (`240`/`244`) that washed out on dark backgrounds. The body now uses the terminal's default foreground (guaranteed to contrast on light, dark, and low-contrast schemes), with bold adaptive accents on the title and section headings for hierarchy

## [1.3.1] - 2026-06-18

### Fixed

- **In-session search accepts `j` and `k` while typing** — fixed a TUI regression where search queries silently dropped those letters because they were intercepted as viewport scroll keys before reaching the search input. Arrow keys still scroll while search is active, and `j`/`k` still scroll after entering search navigation mode

## [1.3.0] - 2026-06-07

### Added

- **Per-provider resume flags: `codex_flags` and `copilot_flags`** — `config.toml` can now bake extra flags into Codex and Copilot resume commands the same way `claude_flags` already does for Claude (e.g. `codex_flags = ["--dangerously-bypass-approvals-and-sandbox"]`). Each provider's flags go where its CLI expects global options: `codex <flags> resume <id>` (before the subcommand — codex rejects them after), `copilot <flags> --resume=<id>`. Applies everywhere commands are built: TUI launch/copy/write/new-terminal/fallback, `debug-prompt`, and the MCP `resume_command` field

### Fixed

- **TUI resume launch for Codex/Copilot ignored configured flags** — the exec path passed no flags for non-Claude providers
- **`docs/CONFIGURATION.md` documented a `dangerously_skip_permissions` boolean that was never implemented** — replaced with the real `claude_flags` / `codex_flags` / `copilot_flags` keys

## [1.2.2] - 2026-06-07

### Added

- **`resume_command` in MCP session payloads** — `search_sessions`, `list_recent_sessions`, and `get_session_messages` now return a ready-to-run command (`cd '<project>' && claude --resume '<id>'`) so consuming agents never stitch a bare resume command from `project` + `session_id`, which fails outside the project directory. Codex commands use the bare rollout UUID, Copilot the `--resume=` form

### Fixed

- **Every emitted resume command includes the `cd <project>` prefix** — copy (`c`), write-to-file (`w`), and the terminal-fallback view could show commands that fail with "No conversation found" when run from another directory; the fallback view also incorrectly cd'd to the last working directory instead of the project path
- **Configured `claude_flags` apply to every emitted command** — TUI copy/write/fallback commands and MCP `resume_command` now include flags from `config.toml`, matching what resume actually runs; previously only the exec path applied them
- **`debug-prompt` shows the real resume prompt** — it rendered the template without the `same_directory`/`different_directory` variables, so conditional sections were silently dropped

### Changed

- **Resume command and prompt assembly consolidated in core** (`internal/core/session`) — command building, working-dir resolution, claude-flag application, and resume-prompt rendering now have a single implementation shared by CLI, TUI, and MCP. A session with no stored project path yields the bare command with a `# project path missing in DB` comment instead of erroring

## [1.2.1] - 2026-06-06

### Fixed

- **Resume command shell quoting**: session IDs and shell `cd` working directories are now quoted across resume and terminal-spawn paths
- **Copilot parser resilience**: malformed lines in `events.jsonl` are skipped instead of dropping the rest of the session transcript
- **Enumerated sync change detection**: skip hashes now use message UUIDs and text content instead of file mtime, avoiding mtime churn while still detecting same-length text edits

## [1.2.0] - 2026-06-06

### Added

- **GitHub Copilot CLI session support** — indexes Copilot CLI sessions from `~/.copilot/session-state/` (full `events.jsonl` transcripts) alongside Claude Code and Codex CLI in the same searchable database (thanks @dmd)
- **Provider-aware resume** — resuming now builds the right command per provider (`claude --resume`, `codex resume`, `copilot --resume=`); previously resuming a Codex session incorrectly launched `claude`
- **Copilot session parser** (`pkg/copilotsessions/`) — parses the Copilot CLI event log, using event IDs as stable message UUIDs
- **`[copilot]` tags** in TUI and CLI output, `--provider copilot` filtering on CLI and MCP tools

### Fixed

- **Stale terms in search index** — the FTS sync triggers used plain UPDATE/DELETE on external-content FTS5 tables, which leaves old terms behind; fixed to the documented delete+insert form, with a one-time migration that rebuilds both indexes
- **Resume prompt quoting** — a resume prompt containing a single quote no longer breaks the spawned terminal command
- **Re-imported message edits** — re-syncing a session whose message text changed in place now refreshes the stored text and search index instead of keeping the old version
- **TUI sync progress totals** — no longer counts subagent and edit-conflict files that the importer skips

## [1.1.9] - 2026-04-22

### Added
- **`view` command** — `ccrider view <session-id>` prints a session as markdown to stdout, using the same output as `export` without needing flags

## [1.1.8] - 2026-04-07

### Fixed
- **Skip corrupted JSONL lines** — the session importer now silently skips corrupted lines (e.g., null bytes from incomplete writes) instead of aborting the entire parsing process.
- **CI configuration and linting** — updated `.golangci.yml` for compatibility with newer linter versions and resolved several pre-existing staticcheck warnings.

## [1.1.7] - 2026-04-06

### Fixed
- **Goreleaser CI failure** — fixed `.golangci.yml` schema error (added `version: "2"` for newer golangci-lint compatibility).

## [1.1.6] - 2026-04-06

### Fixed
- **Goreleaser CI failure** — fixed "exit code 1" by tidying Go modules, removing accidentally tracked binary, and updating GitHub Actions to use official linter action.

## [1.1.5] - 2026-03-26

### Changed

- **Repo-aware session export** — pressing `e` in the TUI now opens an export dialog with a prefilled path instead of immediately writing to cwd. Default destination for repo-backed sessions is `<repo>/.ccrider/exports/session-<id>.md`. Nothing is written until Enter confirms. Closes #10
- **CLI export writes to stdout by default** — `ccrider export <id>` is now pipeable. Use `--repo` for repo-local export, `--output` for explicit path, `--force` to overwrite
- **Export markdown generation moved to core** — shared `internal/core/export/` package replaces duplicated raw SQL in interface layers

### Fixed

- **"Error: success: exported to..." display bug** — export success messages no longer route through `fmt.Errorf`; uses a dedicated status message field

### Added

- **Light theme support** — TUI colors adapt to terminal background using `lipgloss.AdaptiveColor`, fixing unreadable yellow-on-white in light terminals (thanks @seguri)
- **Export directory memory** — remembers last export directory per-repo and globally in config

## [1.1.4] - 2026-03-16

### Fixed

- **Session timestamps off by timezone offset** — "Updated: 7 hours ago" on sessions active minutes ago due to timezone being stripped during time formatting roundtrip (Format without timezone → Parse assumes UTC)
- **Importer uses max message timestamp** — use maximum timestamp across all messages instead of last array element, reducing unnecessary file_mtime fallback
- **"No sessions found" flash on startup** — briefly showed alarming empty-state message before async session load completed; now shows "Loading sessions..." during initial load

## [1.1.3] - 2026-03-09

### Fixed

- **Codex response_item parsing** — parse `response_item` events in addition to `event_msg`, fixing ~16% message loss and eliminating zero-message sessions where Codex CLI used `response_item` exclusively (thanks @APE-147)
- **Filter system boilerplate** — skip AGENTS.md instructions, environment_context, and system-reminder messages that Codex CLI emits as `role=user` response_items
- **Migration for existing users** — one-time migration wipes and re-imports Codex sessions automatically on upgrade, including derived data (summaries, issues, files)

## [1.1.2] - 2026-03-04

### Fixed

- **MCP tool annotations** — all tools now declare `readOnlyHint`, `destructiveHint: false`, `openWorldHint: false`, and `idempotentHint` so clients no longer label them as "destructive, open-world"

## [1.1.0] - 2026-02-28

### Added

- **Codex CLI session support** — indexes OpenAI Codex CLI sessions from `~/.codex/sessions/` alongside Claude Code sessions into a single searchable database
- **Provider filtering** — `--provider codex` or `--provider claude` on CLI list/search, plus `provider` parameter on MCP tools (`search_sessions`, `list_recent_sessions`)
- **Codex session parser** (`pkg/codexsessions/`) — parses Codex rollout JSONL format, maps `event_msg` payloads to the same schema used by Claude sessions, generates deterministic UUIDs via BLAKE3
- **`[codex]` tags** in TUI and CLI list output for non-Claude sessions

### Fixed

- Panic on sessions with IDs shorter than 12 characters
- UTF-8 corruption when truncating multi-byte summaries (bytes → runes)
- Silent zero timestamps from unparseable Codex timestamp fields

## [1.0.0] - 2026-02-28

### Changed

- **BLAKE3 hashing** replaces SHA256 for file change detection — faster and better sync convergence on cloud drives (inspired by @rcny's PR #5)
- **Filename-based session keying** — sessions are now keyed by JSONL filename instead of the parsed `sessionId` field. Fixes hash thrashing where resumed sessions (which reference their parent's UUID) caused multiple files to fight over one DB row
- **MCP response trimming** — deterministic token-based limits on all MCP handlers (was a guessed byte limit on one handler). Measures against actual serialized JSON, respects Claude Code's 25k token hard limit

### Fixed

- **Message relinking** — messages that were stuck under orphan session rows (from the old keying scheme) are now correctly reassigned during sync via `ON CONFLICT(uuid) DO UPDATE SET session_id`
- **MCP protocol corruption** — importer warnings were written to stdout, which IS the MCP JSON-RPC transport. Moved to stderr
- **Crash-safe migrations** — each column addition now checks for its own existence individually, so a crash between two ALTER TABLEs won't leave the schema half-migrated
- **Recovery prompt param name** — recovery mode told Claude to use `session_id` for search, but the actual MCP tool parameter is `current_session_id`
- **Negative limit panic** — MCP handler crashed on negative limit values
- **Trim edge cases** — trim loops could stop with items still over budget; `last_n` mode now correctly trims from front only

## [0.10.0] - 2026-02-01

### Performance

- **3.9x faster imports** - 19s → 2s for ~3000 sessions (74% improvement)
  - Multi-level change detection: mtime+size → hash → parse
  - Pre-load all session metadata in single query (eliminates N queries)
  - Skip 90%+ of files instantly via mtime+size check
  - Only hash/parse files that actually changed
- **Handle arbitrarily large JSONL lines** - tested with 105MB lines
  - Switched from bufio.Scanner (64MB limit) to bufio.Reader
  - No more "token too long" errors on sessions with huge base64 images or tool outputs

### Added

- **File-based change detection** - new DB columns: file_mtime, file_size, file_inode, file_device, file_hash
  - Content-based deduplication via SHA256 hashing
  - Handles filesystem quirks (clock skew, inode reuse)
  - Automatic one-time migration populates tracking data

### Fixed

- Support both RFC3339 and Go time formats when reading DB timestamps
- Silently skip files deleted between directory walk and import (race condition)
- Always skip subagent sessions (they use parent session IDs and would conflict)

### Changed

- Show failure count summary instead of verbose statistics
- Log warnings only for actual errors (parse failures, hash failures)
- Clean startup with no error spam

## [0.9.9] - 2026-01-12

### Fixed

- **Spinner panic on resume** - fixed "send on closed channel" crash when resuming sessions. The spinner's Stop() method is now idempotent, safe to call multiple times (fixes #2).

## [0.9.8] - 2026-01-12

### Added

- **Session recovery mode** - when a session file has been deleted by Claude Code but CCRider still has the conversation indexed, CCRider can start a new session with context from the old one. Prompts user to confirm, checks for CCRider MCP server, and falls back to asking for directory if original paths don't exist.

## [0.9.7] - 2025-01-11

### Fixed

- **project_path not updating on re-import** - sessions imported with wrong project_path (e.g., worktree path instead of main repo) were stuck forever because `ON CONFLICT` didn't update project_path. Now always updates from first message CWD.
- **Date filter comparison** - fixed timestamp format mismatch that caused date filters to fail

### Added

- **`sync --force` flag** - re-imports all sessions regardless of mtime, fixing any stale project_path values
- **CLI date filters** - CLI search now supports same filters as TUI: `after:`, `before:`, `date:`, `project:`

### Changed

- **Centralized filter parsing** - date/project filters moved to core, shared by TUI and CLI
- Supported date formats:
  - Go duration: `after:3h`, `after:24h`, `after:168h` (hours ago)
  - Natural language: `after:yesterday`, `after:tomorrow`, `before:today`
  - Relative: `after:3-days-ago`, `before:last-week`
  - ISO 8601: `after:2024-01-15`, `before:2024-01-15T10:30:00`

## [0.9.6] - 2025-01-08

### Added

- Anchor phrase retry increased for better reliability

## [0.9.5] - 2025-01-04

### Added

- **MCP: generate_session_anchor tool** - generates a unique diceware phrase Claude says aloud to "tag" its session, then searches with anchor_phrase to find earlier context that disappeared due to context compaction
- Anchor phrase search now retries up to 3 times with 500ms delays to handle Claude Code write buffering

### Removed

- **MCP: get_session_detail tool** - redundant with search_sessions + get_session_messages

## [0.9.4] - 2025-01-04

### Added

- **MCP: anchor_phrase for finding current session** - Claude can now search earlier in its own conversation by providing a unique phrase it just said/saw as an anchor. Defaults to last hour for best accuracy.
- **MCP: exact_match parameter** - auto-quotes the query for exact phrase matching (no more Claude failing to quote)

## [0.9.3] - 2025-01-04

### Fixed

- **Search race condition** - fast typing no longer shows stale results
  - Previously: typing "hello" quickly could show results for "hell" if that search completed last
  - Now: sequence numbers ensure only the most recent search results are displayed

## [0.9.2] - 2025-01-01

### Fixed

- **FTS5 search now handles all special characters** - queries with commas, hyphens, @, #, and other punctuation no longer cause syntax errors
  - Previously: `"4 tests, 0 failures"` → FTS5 syntax error
  - Now: properly escaped and searched
- Implemented proper FTS5 query escaping (same approach as sqlite-utils/datasette)
- Removed LIKE fallback for special characters - all searches now use FTS5 with proper escaping
- Preserved wildcard search functionality (`handle*` still works)

## [0.9.1] - 2024-12-30

### Fixed

- Phrase search now works in TUI (quotes were being stripped)
- Auto-balance quotes during live typing to prevent FTS5 errors
- Restored Elvis video to README hero position

## [0.9.0] - 2024-12-30

### Added

- **Anthropic API support** for session summarization as alternative to AWS Bedrock
  - Set `ANTHROPIC_API_KEY` to use direct API instead of Bedrock
- **Filter-only search** - search by date/project without requiring text query
  - `after:yesterday`, `before:2024-11-01`, `project:myapp` work standalone
- **SQLite busy timeout** - 5 second retry on database locks during concurrent access
- Message count and last working directory in CLI search output

### Fixed

- Date filter parsing: `2024-11-01` no longer misinterpreted as time "11:01"
- Hyphenated date filters now work: `3-days-ago`, `last-week`
- TUI search view overflow - header no longer disappears with many results
- Summary and project path truncation in TUI to prevent text spilling off screen
- Skip sessions with fewer than 5 messages during summarization

### Changed

- Improved summarization prompts for better problem-solution focus
- CLI search output format now matches TUI (relative time, message count, shorter paths)

## [0.2.6] - Previous release

See git history for earlier changes.
