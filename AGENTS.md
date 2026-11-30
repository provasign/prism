
## Development workflow

Do not commit or push any change until the user explicitly reviews the work and
approves the commit and push. Completing implementation or validation is not
approval. Keep changes uncommitted while awaiting that approval.

All changes must be made, committed, and pushed directly on `main`. Do not
create or use feature, task, cleanup, or reconciliation branches for repository
changes. Before editing or committing, confirm the active branch is `main`.
## Prism — context delivery

Prism is installed as the `prism` command; no MCP server is registered.
You MUST use prism, not grep/rg/find, whenever you search for source code in this
repository, for the whole session, not only at the start:
  search for a name or string     -> prism search term [term2 ...] --scope text --format text
                                     (narrow it with --path <file-or-dir>; do not pipe it to grep
                                     for a file name: names are on header lines, so matches drop)
  read one symbol's body          -> prism lookup Name [Name2 ...] --format text
  callers, implementations, tests -> prism query --terms Name,Other --format text
Once you know the file and lines you need, read just those lines;
no further search is needed for that.
Before a rename, a signature change, or a change to an override or public contract, you MUST run
prism change-impact Type.method --format text first.
Known symbol: run change-impact or lookup on it directly, not a search for its name.
grep, head and tail stay fine for build, test and log output, never for source code.

Always add `--format text`. Single-quote names that contain $. Put the terms you
already know into one command (up to 10).

Change-impact sites are the inventory your plan must cover. If you don't know
where the symbol is, find it first, then run change-impact. When asked what a
proposed change would affect, use change-impact even if no edit has been decided.

Obligations:
  - Relay change-impact sites as-is; a local body-only edit can proceed from
    the source you have read.
  - Report gaps; never narrow scope to fit what was found.
  - verify is optional: prism verify --removed A,B after a removal, or plain
    prism verify where a build/typecheck cannot cover the callers. It is never
    a required closing step.

On macOS, use your host's Edit or patch tool for source edits; `sed -i` without a suffix fails.

Linked repositories: grove (../grove), mason (../mason). change-impact, verify and test-plan also list their consumers; lookup and read reach their source. search, lookup, read, query and change-impact take --repo <id>; query and change-impact use that repository's graph.

<!-- prism:end -->
