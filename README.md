# zlog

A local Go CLI/TUI log analyzer, filter, anonymizer, and BYOK AI root-cause explainer built with Cobra, Bubbletea, and Lipgloss.

## Features

- **Deterministic 4-Grammar Cascade + systemd journald:** Parses `JSON` (including normalized `journalctl -o json` with syslog priority and byte-array `MESSAGE` support) -> strict `logfmt` -> `HTTP CLF/Combined` (Nginx, Apache, Caddy, HAProxy) -> `Plain Text / Syslog RFC 3164 / Daemon prefixes` (PostgreSQL `UTC [PID]`, Tomcat threads).
- **Stateful Multiline Stacktrace Merging:** Recognizes indented frames and unindented Java, Python, Go, and Node.js stacktraces, merging them into their parent entry in the TUI (`RingBuffer`) for unified regex search, `(+N lines)` row badges, and split-pane inspection while keeping `-p` plain/pipe mode unbuffered.
- **Bounded O(1) Memory:** Plain/pipe mode (`-p` or non-TTY stdout) streams with zero buffering; interactive TUI mode uses a fixed 50,000-entry `RingBuffer` polled at 100 ms with O(screen_height) virtualized row rendering and monotonic `Seq` cursor pinning.
- **8-Layer Deterministic Anonymizer (`--redact`):** Masks provider tokens, JWTs, URL credentials, `Bearer`/`Basic` auth headers, sensitive JSON/logfmt key-value pairs, emails, `net/netip`-validated IPv6/IPv4 addresses, and high-entropy secrets (Shannon entropy fallback) with consistent session placeholders (`[IP_1]`, `[JWT_1]`, `[TOKEN_1]`, `[CRED_1]`, `[SECRET_1]`, `[EMAIL_1]`) and bounded FIFO eviction (10,000 entries). Runs *before* parsing so raw secrets never enter memory or break JSON/CLF/logfmt grammars.
- **BYOK AI Root Cause Analysis (`e`):** Uses only Go's standard library (`net/http`) to call any OpenAI-compatible `/v1/chat/completions` endpoint (Ollama, Gemini, Groq, OpenRouter, or custom). Enforces mandatory pre-send redaction with an interactive preview confirmation drawer and a strict `Local -> Cloud` privacy trust boundary.

## Installation

Requires **Go 1.27+** (see `go.mod`).

```bash
# Build from source
git clone https://github.com/AdrianTsybukh/zlog.git
cd zlog
go build -o zlog .

# Or install into $GOPATH/bin
go install .
```

## Usage Examples

```bash
# Tail and follow a log file interactively (handles logrotate & copytruncate)
zlog -f /var/log/app.log -w

# Pipe logs through zlog, redact secrets, and stream plain stdout
cat prod.log | zlog --redact -p > sanitized.log

# Stream systemd journal entries (last 1000 by default)
zlog -j

# Follow specific systemd units with last 500 lines and live redaction
zlog -u nginx -u sshd -n 500 -w -r

# Filter by minimum severity and regex pattern
zlog -f /var/log/app.log -l warn -s "timeout|deadlock"

# Use a custom AI config file and Ukrainian explanation output
zlog -f /var/log/app.log --config ~/.config/zlog/config.json --ai-lang uk
```
## Video Preview
### Tail and follow interactively + redact mode
https://github.com/user-attachments/assets/2d8d589d-8ca3-4b64-a6ca-4550e6a246ce

### AI Root Cause Explanation
https://github.com/user-attachments/assets/60ed4041-84e8-482a-9724-303deb1e5976

## CLI Flags Reference

| Flag | Short | Type | Default | Description |
| --- | --- | --- | --- | --- |
| `--file` | `-f` | `string` | `""` | Path to log file (reads from stdin when empty) |
| `--level` | `-l` | `string` | `""` | Minimum log level (`trace`, `debug`, `info`, `warn`, `error`, `fatal`, `all`) |
| `--search` | `-s` | `string` | `""` | Regex pattern to filter log lines |
| `--watch` | `-w` | `bool` | `false` | Follow file or journal for newly appended log lines |
| `--plain` | `-p` | `bool` | `false` | Force plain stdout streaming mode even in an interactive terminal |
| `--redact` | `-r` | `bool` | `false` | Anonymize sensitive data (tokens, passwords, emails, IPs, high-entropy secrets) |
| `--journal` | `-j` | `bool` | `false` | Read logs from systemd journal via `journalctl` |
| `--unit` | `-u` | `[]string` | `nil` | Filter systemd journal by unit (implies `--journal`; repeatable) |
| `--lines` | `-n` | `int` | `1000` | Number of recent journal entries to fetch (`0` for all) |
| `--config` | | `string` | `""` | Path to JSON config file (defaults to `~/.config/zlog/config.json`) |
| `--ai-provider` | | `string` | `""` | Initial AI provider name override |
| `--ai-lang` | | `string` | `"en"` | AI explanation language (e.g. `en`, `uk`) |

Validation rules:
- `--journal` / `--unit` cannot be combined with `--file`.
- `--lines` must be `>= 0`.

## TUI Keybindings

Press `?` inside the TUI at any time to toggle the built-in help overlay.

### Navigation
| Key | Action |
| --- | --- |
| `j` / `k` or `↑` / `↓` | Move cursor down / up (moving up pauses auto-scroll) |
| `PgUp` / `PgDn` | Page up / down |
| `g` / `G` | Jump to top (`PAUSED`) / jump to bottom (`LIVE`) |
| `]` / `[` | Jump to next / previous `ERROR` or `FATAL` entry |

### Filtering
| Key | Action |
| --- | --- |
| `0`–`6` | Set log level (`0` = `ALL`, `1` = `TRACE`, ..., `6` = `FATAL`) |
| `l` | Cycle log level |
| `=` | Toggle exact (`=WARN`) vs. threshold (`WARN+`) severity mode |
| `/` | Open regex search input (`Enter` apply, `Esc` cancel; empty `Enter` clears) |

### Inspector & AI
| Key | Action |
| --- | --- |
| `Enter` | Toggle split-pane JSON/entry/stacktrace inspector (or send/retry inside AI drawer) |
| `Tab` | Switch keyboard focus between the log list and inspector viewport |
| `e` | Open AI explanation confirmation (or cached result) for selected entry |
| `y` | Confirm and send AI request (works directly while preview viewport is focused) |
| `v` | Toggle exact redacted prompt preview in AI confirmation drawer |
| `p` | Switch active AI provider |
| `R` | Force refresh AI explanation (bypassing per-`Seq` cache) |
| `Esc` | Close inspector, close help overlay, or cancel in-flight AI request |

### General
| Key | Action |
| --- | --- |
| `?` | Toggle keybindings help overlay |
| `q` / `Ctrl+C` | Quit |

## AI Configuration & Privacy Model

Copy [`config.example.json`](config.example.json) to `~/.config/zlog/config.json` and export the environment variables for any cloud providers you want to enable (never hardcode keys in config files):

```bash
mkdir -p ~/.config/zlog
cp config.example.json ~/.config/zlog/config.json
export GEMINI_API_KEY="..."
export GROQ_API_KEY="..."
```

### Configuration Precedence
1. `--config <path>` (must exist and parse cleanly when explicitly provided).
2. Default user config file (`~/.config/zlog/config.json` via `os.UserConfigDir()`).
3. Custom environment provider if `ZLOG_AI_URL` is set (uses `ZLOG_AI_KEY` and `ZLOG_AI_MODEL`, defaulting to `llama3.2`).
4. Auto-detected cloud providers from environment in order: `GROQ_API_KEY` (`groq-free`), `GEMINI_API_KEY` (`gemini-free`, model `gemini-3.5-flash-lite`), `OPENROUTER_API_KEY` (`openrouter-free`).
5. Fallback to `ollama-local` (`http://127.0.0.1:11434/v1`, model `qwen2.5-coder:7b`).

### Failover & Strict Local-to-Cloud Trust Boundary
- **Mandatory Pre-Send Redaction:** Before any AI prompt is sent (even if `--redact` was not passed on the CLI), `BuildRequestContext` runs the chronological context window (`context_before` + target + `context_after`, truncated to `max_payload_bytes` / `max_line_chars`) through a fresh `redact.New()` instance and shows the masked counts and full preview (`v`) before sending.
- **Automatic Local Classification:** Each provider's `local` flag is always validated via `IsLocalURL(base_url)` (`localhost` or loopback IP via `net/netip.ParseAddr().Unmap().IsLoopback()`), so external hosts can never be spoofed as local.
- **Strict Trust Boundary:** Allowed failovers are `Cloud -> Cloud`, `Cloud -> Local`, and `Local -> Local`. **Automatic `Local -> Cloud` failover is strictly blocked** — if a local provider (e.g., `ollama-local`) fails, `zlog` stops immediately and returns a privacy notice prompting you to switch providers manually with `p`.
- **HTTP Failure Policy:**
  - `429 Too Many Requests`: puts provider into cooldown (`Retry-After` header or 60 s default) and fails over.
  - `5xx` / timeout / connection error: records attempt in `FailoverTrace` and fails over (within trust boundary).
  - `401` / `403` / `404` / missing cloud API key: disables provider for the session with the extracted error message (supporting both OpenAI object and Google array-wrapped error envelopes) and fails over.
  - `400 Bad Request`: returns immediately without looping providers.

## Performance & Benchmarks

Measured on **Intel Core i5-9600K (6 cores, `linux/amd64`)**.

### Go Microbenchmarks

```bash
go test -bench=. -benchmem ./internal/parser ./internal/store ./internal/redact
```

| Benchmark | Latency | Memory / Op | Allocs / Op | Notes |
| --- | ---: | ---: | ---: | --- |
| `BenchmarkRingBufferAdd` (50k cap) | 31.89 ns/op | 0 B/op | 0 allocs/op | Mutex-protected sliding window |
| `BenchmarkRingBufferQuery/LevelThreshold` (50k) | 1.08 ms/op | 5.20 MB/op | 1 alloc/op | Full 50k scan |
| `BenchmarkRingBufferQuery/LevelAndRegex` (50k) | 1.24 ms/op | 5.22 MB/op | 3 allocs/op | Level + compiled regex |
| `BenchmarkParse/logfmt` | 671.0 ns/op | 880 B/op | 11 allocs/op | Backtracking-free tokenizer |
| `BenchmarkParse/JSON` | 2,208 ns/op | 640 B/op | 17 allocs/op | Stdlib `encoding/json` |
| `BenchmarkParse/PlainPostgreSQL` | 2,371 ns/op | 506 B/op | 14 allocs/op | Timestamp + `UTC [PID]` + level |
| `BenchmarkParse/CLF` | 2,481 ns/op | 716 B/op | 10 allocs/op | Nginx/Apache Combined format |
| `BenchmarkRedact/CleanLine` | 3,010 ns/op | 0 B/op | 0 allocs/op | Zero-alloc fast-path on clean lines (~35x faster than `SensitiveLine`) |
| `BenchmarkRedact/SensitiveLine` | 104,930 ns/op | 3,773 B/op | 32 allocs/op | IP + email + JWT + token + URL cred + password (vs. 116,489 ns/op before fast-path) |

### End-to-End 200,000-Line (23 MB) Comparative Benchmark

| Tool / Mode | Wall Time | Peak RSS | Role |
| --- | ---: | ---: | --- |
| `zlog -p` | 0.58 s | 16.1 MB | Multi-grammar parse + filter + normalize (streaming) |
| `zlog -p --redact` | 1.66 s | 15.9 MB | 8-layer anonymization + parse + filter (O(1) RAM) |
| `lnav -n` | 0.83 s | 51.7 MB | Interactive log navigator (headless mode) |
| `jq` | 0.43 s | 4.1 MB | JSON-only processor |
| `grep -E` | < 0.01 s | 2.5 MB | Raw text search baseline (no structured parsing/redaction) |
| `rg` | < 0.01 s | 28.6 MB | Multi-threaded raw text search baseline |
## Architecture & Testing

Data flows strictly left-to-right:
- **Plain / pipe mode:** `source.Source` -> `redact.Redactor` (optional) -> `parser.Engine` -> `domain.Filter` -> `ui.FormatEntryPlain`
- **Interactive TUI mode:** `source.Source` -> `redact.Redactor` (optional) -> `parser.Engine` -> `store.RingBuffer` <- polled at 100 ms by `ui.Model` (with on-demand `ai.Router`)

```text
.
├── main.go                 # Entrypoint
├── cmd/                    # Cobra CLI flags, TTY/stdin routing, plain & TUI pipelines
└── internal/
    ├── domain/             # Level, LogEntry, Filter (threshold & exact level + regex)
    ├── source/             # ReaderSource (stdin), FileSource (-w rotation), JournalSource (-j/-u/-n)
    ├── redact/             # 8-layer anonymizer, netip IP validation, Shannon entropy, FIFO cache
    ├── parser/             # 4-grammar cascade (JSON/journald, logfmt, CLF, plain/syslog) + stacktraces
    ├── store/              # Bounded 50k RingBuffer, monotonic Seq, stacktrace merging, ContextAround
    ├── ai/                 # Config loader, prompt builder, OpenAI-compatible client, failover router
    └── ui/                 # Bubbletea Model, virtualized list, JSON/AI inspector, help overlay
```

Run static analysis, race-checked tests, and build verification:

```bash
go vet ./...
go test -race -count=1 ./...
go build ./...
```

## License

[MIT](LICENSE)
