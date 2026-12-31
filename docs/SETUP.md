[Prism](../README.md) / Setup

# Set up Prism

[Installation](../README.md#install) · [Agent setup](#quick-start) · [CLI or MCP](#cli-or-mcp) · [Troubleshooting](#help-and-diagnosis) · [Upgrades](#upgrading-from-1x)

## Installation options

Choose a command in the [installation guide](../README.md#install). For an unfamiliar checkout, run `prism untrust .` before indexing. This disables repository build tools and limits analysis.

### Standalone installer

- It verifies the SHA-256 checksum, and the release's signature or build attestation when
  `cosign` or a logged-in `gh` is installed. `PRISM_REQUIRE_PROVENANCE=1` makes that check required.
- It writes to `~/bin`. Set `INSTALL_DIR` to choose another directory.
- It does not edit your shell rc file unless you pass `--modify-path` (`… | bash -s -- --modify-path`).
- `--dry-run` lists what it would write.
- It verifies the installed version and removes Prism registrations left by the old global
  configuration model.

### Switching installation methods

- Use either Homebrew or the standalone installer, not both. If both are present with different
  versions, `prism init` and the MCP server report their paths.
- Running Prism MCP servers keep working through an upgrade: each switches to the new binary on
  its next request. `--stop-servers` stops them instead.
- After changing installation methods, run `prism cleanup-global`, then `prism init` in each project.

**From source:** `make build` builds the binary and `make test` runs the full test suite.

## Quick start

From the root of a repository:

1. **Set up your coding agents.**

   ```sh
   prism init .
   ```

   Init asks which agents to configure and how they should reach Prism (CLI or MCP; see below).
2. **Build the index.**

   ```sh
   prism index .
   ```

   The first query builds a missing index. To watch it run, use `prism index .` directly.
   Progress goes to stderr. A terminal shows a live status line. In a pipe or agent shell,
   jobs longer than ten seconds print a line per step. Set `PRISM_NO_PROGRESS=1` to hide it.
3. **Restart your coding agent.** In Claude Code with MCP, approve the expected servers in `.mcp.json` and check with `claude mcp list`.
4. **Review the generated files.** Share the configuration with your team if it belongs in the project.

### What `prism init` does

- Detects installed and previously configured agents, recommends those, and asks which to configure.
- Asks how agents reach Prism, and writes `prism.yaml` and the agents' instruction files.
- `prism init --dry-run .` prints a diff of every file it would write, and writes nothing.
- `prism uninstall .` later removes exactly what init added (recorded in
  `.grove/install-manifest.json`) and leaves every other byte of those files alone.

### CLI or MCP

| | CLI (default) | MCP |
|---|---|---|
| How agents call Prism | Run the `prism` command in their shell | One compact `prism` tool, served by a project-local MCP server |
| Suits | Occasional calls. The configuration the reference benchmark measured | Repeated discovery, especially in a large repository: the resident server stays warm |
| Needs | `prism` on the agent's PATH | The agent's MCP support |

- CLI init removes Prism's own MCP registration from the selected agents' project configs.
- The interactive prompt shows a hint based on source size. It does not change the default or claim a cost saving.
- A project whose `prism.yaml` records no interface was set up when MCP was the default. Init keeps it on MCP unless you pass `--interface cli`.

With MCP, the `prism` tool has seven operations:

| Operation | What it does |
|---|---|
| `search` | Locates symbols and source text |
| `query` | Returns budgeted source around named anchors, callers, and tests |
| `read` | Reads a known file or range, and deduplicates unchanged repeat reads |
| `lookup` | Returns known symbol bodies, marking any omitted content |
| `change_impact` | Returns indexed declarations, implementation families, and caller candidates |
| `verify` | Reviews a diff against indexed potential impact sites |
| `missing_implementations` | Lists the types that do not yet implement an interface member, including one you are about to add |

### Setup without prompts

Without an interactive terminal, even a dry run needs an agent selection. To preview the CLI configuration for Codex without writing files, run

```sh
prism init --harness codex --interface cli --dry-run .
```

Review the diff, then omit `--dry-run` to apply the configuration.

| Command | Effect |
|---|---|
| `prism init --harness claude,codex .` | Configure these agents |
| `prism init --harness claude,codex --interface cli .` | Also set the interface (`cli` or `mcp`) |
| `prism init --yes .` | Reuse the agents and interface recorded in `prism.yaml` |
| `prism init --refresh .` | Rewrite only the agents already configured, never adding new ones; reuses the recorded interface |

- Agent ids: `claude`, `codex`, `cursor`, `windsurf`, `vscode`, `gemini`, `opencode`, `copilot` (GitHub Copilot CLI), `kiro`.
- A first-time non-interactive init never assumes all agents, and defaults to CLI.
- **Windsurf** gets `AGENTS.md` steering only: its MCP configuration is user-global, which Prism does not modify.
- **Codex** loads the generated `.codex/config.toml` once the repository is trusted. Accept Codex's project-trust prompt, then restart or reload the session. Your own settings for Prism in that file (`enabled`, `env`, time limits) and your comments stay when `prism init` runs again. A file it cannot add to safely is left as it is, and it says why.

### What gets indexed

- What git would track: anything your `.gitignore` excludes is skipped.
- To keep other paths out (recorded data, fixtures, generated files), list them in a `.groveignore`
  in the same syntax. Nested `.groveignore` files apply to their directory.
- Search skips those paths too, so exclude only what agents never need to find.

### When indexing is stopped or fails

- **Stopped halfway** (Ctrl-C, a time limit in CI or in an agent): the next command works through the
  same files again and finishes the index. `prism doctor --integrity` says `unfinished` until then.
- **A compiler fails or runs out of time**, for example while a file imports a package that is not
  written yet: its earlier results stay, and the changed files are analyzed again with the next change
  or when a retry is due. `prism index` names what is still missing.
- **Several processes**: a running MCP server, `prism watch` and commands can use one index. Each sees
  what the others indexed.

`prism index --force` does everything again. It is needed only after a repair outside the repository
that nothing in it shows, such as a login for the registry its build downloads from.

### Sharing an index

The first index of a large repository runs its compilers and can take minutes. An index depends only
on what is in the files, so one built in CI serves every checkout of the repository: a laptop starts
from it and indexes what differs.

```bash
prism index --save shop.idx           # in CI, after a merge; then upload the file
prism index --load shop.idx           # on a laptop: a file, or an https address
export PRISM_INDEX_CACHE='https://artifacts.example.internal/prism/{repo}.idx'   # or a shared folder
prism index                           # a first index starts from there when there is one
```

- `{repo}` is the repository's name (`gitlab.example.com/pay/orders`): escaped in an address, with
  `__` for each slash in a folder. `PRISM_INDEX_CACHE_TOKEN` is sent as a bearer token. Both are read
  from the environment only, so that a repository cannot say where your token goes.
- The saved index may be of an older commit. Files are compared by content, and the result is the
  same as an index built from nothing: compared edge for edge on three repositories.
- It is refused when it is of another repository, was made by a Prism with another resolver, or is
  damaged. With `PRISM_INDEX_CACHE` the index is then built in full, and a line says why.
- It holds names, signatures, doc comments, paths and the call graph, and no function bodies. Give
  it the access the repository has. Whoever can write it decides what Prism says about the code: let
  only CI write it.
- Measured: Gitea (3,920 files) 24 s without, 0.8 s with.

## Help and diagnosis

```sh
prism --help     # the complete, authoritative command and flag list
prism doctor .   # index, engine and language status, plus machine checks
```

`prism doctor` checks the machine too, and each warning ends with its fix:

- a missing or too-old toolchain for the repository's build files
- more than one `prism` on PATH
- an agent's MCP config whose `prism` cannot run

## Read-guard hook (Claude Code)

```sh
prism init --read-guard .      # install
prism init --no-read-guard .   # uninstall
```

The hook denies a native `Read` of a line range Prism already delivered earlier in the same
session, and points the agent back at what it already has instead of paying for it twice.

- Off by default. Claude Code only, because hooks are a Claude Code mechanism.
- The published benchmark did not use it.
- Both flags are standalone: neither runs the rest of `init` or asks which agents to configure.

**When a delivered range stops counting.** As soon as its file may have changed:

- an `Edit`, `Write`, `MultiEdit` or `NotebookEdit` of the file drops that file's ranges
- a Bash command that can rewrite files drops all ranges: `git checkout`/`stash`/`reset`/`apply`
  and similar, `patch`, `sed -i`, `mv`/`cp`, formatters, codegen, redirects into files
- a file whose mtime or size differs from delivery time is never blocked
- ranges belong to the Claude Code session that received them

**What `--read-guard` writes**

- `.claude/hooks/prism_read_tracker.py` and `.claude/hooks/prism_read_guard.py`
- in `.claude/settings.json`: two `PostToolUse` entries (on `mcp__prism__prism`, and on
  `Edit|Write|MultiEdit|NotebookEdit|Bash`) and one `PreToolUse` entry (on `Read`)
- session state in `.claude/prism-read-guard/`, which ignores itself in git

It only adds entries. A hook you already have on `Read` or elsewhere is never modified or
replaced; Prism's runs alongside it. Re-running `--read-guard` upgrades an older install in place.

**What `--no-read-guard` removes:** exactly what `--read-guard` added. That is the two scripts,
only the `settings.json` entries whose command is Prism's own (other hooks on the same matcher
stay), and the state, including the `.prism-read-tracker.json` file older releases kept at the
project root.

## Language support

Prism indexes Go, TypeScript/TSX, JavaScript/JSX, Python, Java, Rust, C/C++, C#, PHP, Swift,
Kotlin, Objective-C, COBOL, and JCL, through the embedded Grove engine.

- Semantic depth varies by language, and by the native toolchain available in the repository.
- COBOL and JCL are structural and heuristic only, with no published accuracy oracle yet.
- References into other repositories and dependencies: compiler-resolved for Go, Java and
  TypeScript; typed by the build's classpath for Kotlin; import-scoped for Python, Rust and PHP;
  matched by name for C#. See [what is recorded](MULTI_REPO.md#what-is-recorded-per-language).
- Calls between services (HTTP, gRPC, queues, tables) are found through a link server. See
  [Calls between services](SERVICES.md).
- `prism doctor` reports each language's indexing and resolution tier and its limitations
  (Grove's own capability manifest) under its `languages` key, alongside index and engine status.
- TypeScript and JavaScript are analyzed in a Node process. Its heap limit is half the machine's
  memory (on Linux, half the container's limit when that is lower), between 2 GB and 16 GB. If a
  monorepo's largest project needs more, `prism index` says the analysis ran out of memory and names
  the project; set `GROVE_TS_HEAP_MB` (in MB) to raise the limit, then index again.

## Interfaces

- **CLI:** local interactive use and CI
- **MCP over stdio:** Claude Code, Cursor, VS Code, Codex, Gemini, OpenCode, GitHub Copilot CLI, Kiro, and other MCP clients
- **Browser:** `prism graph` — interactive graph explorer on localhost
- **HTTP:** `prism serve --port 8888`; see [HTTP API](HTTP_API.md)
- **Go library:** see [Go library](GO_KIT.md)

Grove is embedded in the Prism binary. Prism users do not need to install or run a separate graph service.

## Security and privacy

Prism analyzes the local working tree and stores its index locally. The default MCP transport is stdio. The optional HTTP server and `prism graph` bind to loopback and require a per-run token.

Indexing Java (Maven/Gradle), TypeScript and Rust runs the repository's own build tools. Prism prints a one-time notice when it does; for a repository you do not trust, run `prism untrust .` (or set `PRISM_UNTRUSTED=1`): its build tools never run, analysis for those languages is name-based, and it links no other repository. It holds for every directory below the one you name and for the repository's other git work trees. `prism trust .` records the opposite and silences the notice.

rust-analyzer runs a crate's build scripts and proc macros, and gets no secret of your environment. A build that needs a variable (sqlx's `DATABASE_URL`) is given it by name: `PRISM_BUILD_ENV=DATABASE_URL`.

`prism index --untrusted` does the same for one repository without recording a decision: later commands that refresh that index keep its build tools off too, and say so, until one is run with `--trusted`.

### Maven builds that need arguments or credentials

To resolve library types, indexing asks Maven for the project's classpath. Some builds only work with more than a plain `mvn`:

| The build needs | Give it as |
|---|---|
| A property its `pom.xml` leaves open (`<version>${revision}</version>`), the same for everyone | `maven_args: -Drevision=local` in `prism.yaml`, or a line in `.mvn/maven.config` |
| Arguments of a CI job (`-s ci/settings.xml`, a commit hash) | `PRISM_MAVEN_ARGS`. `MAVEN_ARGS` and GitLab's `MAVEN_CLI_OPTS` are used too |
| Credentials your own `~/.m2/settings.xml` reads as `${env.NAME}` | Nothing: the variables that file names are passed |
| Credentials a settings file inside the repository reads | `PRISM_BUILD_ENV`: names or patterns, `REPO_USER, REPO_*` |
| JVM options: a proxy, a trust store | `MAVEN_OPTS`, `GRADLE_OPTS` or `JAVA_TOOL_OPTIONS`, as for the build itself |

A Maven or Gradle run gets no other variable of yours. `PRISM_BUILD_ENV` is read from the environment only, never from `prism.yaml`: a repository must not choose which of your secrets its build can read. It applies to Gradle as well. Options that would hide Maven's output (`-q`, `-l`, `-T`) and goals are left out.

Text search and `read` withhold the contents of `.env`, key and credential files unless you pass `--include-sensitive`; `sensitive_paths:` in `prism.yaml` adds patterns, for the folder of that `prism.yaml`. Of a file you name there, no command shows a line, a signature or a comment, code included: you get names, places and callers. (A file that is only sensitive by its name, such as `secrets.go`, still answers a `lookup` or `query` with its functions.) Patterns are written [as in a `.gitignore`](LINK_SERVER.md#keeping-files-back). A name with a blank or a comma goes in quotes. A pattern you add wins over the exception for `.env.example`. See [SECURITY.md](../SECURITY.md) and [THREAT_MODEL.md](../THREAT_MODEL.md) for reporting and trust-boundary details.

## Upgrading from 1.x

Homebrew and the installers need nothing special. Check these if you have scripts, a Go import or an old
setup:

- **The Go module is `github.com/provasign/prism/v2`.** Change `pkg/kit` imports to
  `github.com/provasign/prism/v2/pkg/kit`, and run
  `go install github.com/provasign/prism/v2/cmd/prism@latest`.
- **Text is the default output of every command.** A script that parses JSON must pass `--format json`.
- **Exit codes are one table** (`prism help exit-codes`): 4 for a name that does not exist, 5 for an
  ambiguous name, 70 for a failure.
- **`search`, `lookup` and `read` take the directory only from `--dir`.** Every positional argument is a
  term, a name or a file.
- **The MCP server has one tool, `prism` (op + args).** `prism mcp --legacy` is gone. The `prism_*` names
  stay routes of the [HTTP API](HTTP_API.md) and names for `pkg/kit`, except `prism_savings`.
- **New setups default to the CLI interface.** Existing setups keep MCP unless you pass `--interface cli`.
- **MCP configs name plain `prism`.** `prism doctor` flags one that names an absolute path, and
  `prism init --refresh` rewrites it.
- **Secret files are withheld** from search and read. `--include-sensitive` shows them.
- **`PRISM_SEARCH_SHAPE` and `mcp_surface` do nothing now.** `prism init` removes the key.
- **From 0.x:** run `prism init` with 1.9.1 first, which migrates the old files, or remove them by hand.

To upgrade a link server, see [its own notes](LINK_SERVER.md#upgrading). What each release changed is in
the [release notes](https://github.com/provasign/prism/releases).
