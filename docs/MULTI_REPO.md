[Prism](../README.md) / Working across repositories

# Working across repositories

[Quick start](#quick-start) · [Commands](#commands) · [Strength of an answer](#how-strong-each-answer-is) · [Languages](#what-is-recorded-per-language) · [Link server](#link-server) · [Limits](#limits)

Prism answers for one repository. Linking other repositories to it lets the same commands cover
them: `lookup` and `read` reach their source, `search` counts and lists their matches, and
`change-impact`, `verify` and `test-plan` report who uses a symbol outside the repository.

Each repository keeps its own index. Nothing is merged; links are followed when a question is asked.

## Quick start

```
cd library
prism workspace add ../app          # or any path: /somewhere/else/app
prism change-impact Client.Send     # now lists the call sites in app
```

One command, from either side; neither repository needs `prism init` first. `workspace add`
writes the link into this repository's `prism.yaml` (starting the file if there is none, but
never in your home directory), records the other end on this machine so `app` also sees
`library`, and builds `app`'s index if it has none. `prism init --workspace auto` sets up agents
and links the related checkouts it finds in one step.

To find related checkouts instead of naming them: `prism workspace discover`, then
`prism workspace discover --link`.

## Three kinds of linked repository

| Kind | What it is | How to link |
|---|---|---|
| Local checkout | A directory on this machine | `prism workspace add <path>` |
| Cache clone | A repository that is not checked out, fetched read-only at one commit | `prism workspace add https://host/org/repo.git@v1.2.0` |
| Link server | Repositories known only from link data their CI uploaded | `workspace_server: https://...` in `prism.yaml` |

## Commands

```
prism workspace                     what is linked: path, branch@commit, index, why
prism workspace add <path>...       link checkouts (--id <name>, --no-index)
prism workspace add <git-url>[@ref] fetch into the cache, index, link on this machine
prism workspace remove <id>         unlink both ends; the checkout is not touched
prism workspace discover [--link]   related checkouts found in manifests, with the evidence
prism workspace fetch               re-resolve cache clones' branches
prism workspace prune               delete cache clones nothing links to
prism workspace export | push       write or upload this repository's link bundle
prism workspace read <repo>@<commit> <file> [<from>-<to>]  lines of a file there
                                    lines of a file there, from a checkout or your Git host
prism workspace trace <route>       follow a request across services (needs a link server)
```

A plain folder that holds several checkouts can declare them once: run
`prism workspace add app lib other` in that folder, and each checkout sees the others.

## When a link takes effect

A `workspace_repo:` line in `prism.yaml` is a proposal. It takes effect on a machine once you run
a `prism workspace`, `prism init` or `prism index` command in the repository (or parent folder)
that declares it. Until then answers name the repository as "link not confirmed". This is so a
repository you cloned cannot make Prism read other directories through a file it committed.

Even confirmed, a target is refused if it contains this repository, is the home directory or
above it, or has no sign of being a repository. In a repository you have not trusted
(`prism untrust`, `PRISM_UNTRUSTED=1`, or `GROVE_UNTRUSTED=1`) nothing is linked at all.

`prism init` lists related checkouts and links them only with `--workspace auto` or a yes.

## Discovery

`discover` reads manifests only: `go.mod`, `go.work`, `package.json`, `Cargo.toml`,
`pyproject.toml`, `requirements.txt`, `pom.xml`, `build.gradle(.kts)` with `settings.gradle`,
`composer.json`, at the repository root and in package directories below it. It reports:

- a checkout the build already points at (`go.work`, `replace => ../x`, `file:`, Cargo `path`,
  Gradle `includeBuild`, `pip -e`, Composer `path`);
- a sibling directory that declares a package this one requires, or requires one this declares;
- the same, for any repository Prism has been set up in elsewhere on the machine;
- `unlinked:` lines for required packages with no checkout found, with a fetch URL where the
  package name gives one.

Gradle files are read by pattern: computed dependencies are not seen. `.csproj` is not read.

## What each command does

- `lookup Name` — a name this repository does not define is shown from the linked repository that
  does. A package qualifier must match (`store.Normalize` is looked for in a `store` package), a
  repository this one requires ranks first, and candidates that still tie are listed as ambiguous.
  `--repo <id>` asks one linked repository directly. `--path <path>` is an alias for the
  `--file` disambiguator; it also works with an explicit linked repository. A copied
  linked path selects that repository even without `--repo`, so a local homonym does not win.
- `read ../grove/pkg/x.go` — reads a file in a linked repository.
  `read pkg/x.go --repo grove` also selects that repository, supports line ranges and file
  batches, and keeps output paths relative to the current project. Text reads do not need an index.
- `search term` counts matches and previews up to five source lines per linked
  repository. Word and case flags apply to linked searches too. Each term counts
  once per matching line. A file matching several terms counts as one file in
  the summary. Several lines of one file stand under its path. Repositories that
  were searched in full without a match are named once, together. Use `--repo <id>`
  for one repository or `--repo all` for all.
  `--files-only` lists paths without source text (by default five per linked
  repository in the preview or 100 per repository and term in explicit listings).
  Add `--exhaustive` to raise listing limits and include test lines.
  `INCOMPLETE` warns about coverage gaps such as unreadable files, skipped
  large files or timeouts. To search a file over 2 MB directly, use
  `--repo <id> --path <file>` with its repository-relative path.
- `change-impact Name` — leads with the sites in other repositories, then this repository's.
  `--repo <id>` anchors the query in that repository's graph. Up to ten names can be batched
  in one invocation, sharing one graph client and handler, with a separate result or error
  for each name. Bare words are names even when a directory has the same name; select a
  directory with `./path`, `../path`, an absolute path, or `--dir <path>`. `--path` is also an alias
  for its existing `--file` disambiguator.
- `verify` — its first line says when linked repositories reference a contract the diff changed or
  removed, looked up under the old name. `--strict` fails on that. `verify --removed` counts
  whole-identifier lines in linked repositories.
- `test-plan` — lists tests in other repositories that reference a changed symbol.
- `query` — answers for this repository and says so in one line when repositories are linked.
  `query --terms Name --repo <id>` selects a linked repository's graph instead. It does not
  merge unrelated graphs; use `change-impact` for consumers of the selected contract.
- `map` — after this repository's components and edges, lists the edges crossing the repository
  boundary: `uses` (this repository's component → a linked repository's), `used by` (a linked or
  uploaded repository's component → this one's), each with its weight and evidence, and a coverage
  line (what was read, what was not and why, references into repositories that are not linked).
  `--expand 'app:handler->store'` lists one cross edge's sites; `--component` filters; `--no-repos`
  leaves them out; JSON adds `crossRepo`.
- `graph` — the root view draws each linked or uploaded repository as one node, joined to the
  packages that use it or that it uses (switch **Other repos**). Selecting it lists the edges with
  their sites, commit and source. Change impact on a symbol lists every other repository's sites
  in its panel ("listed, not drawn") and counts them in its verdict.

Paths into a linked checkout are relative to this repository's root (`../app/main.go`), so they
can be passed straight to an editor. Explicit `query --repo`, `change-impact --repo`, and
`lookup` with a selected repository and a `--file` or `--path` disambiguator name the selected root and use
paths relative to that root; their JSON output contains `repository`, `root`, and `result`.
Cache clones are printed with absolute paths, under a line
saying they are read-only reference source.

Graph selection by `--repo` (including lookup selected by a copied linked file path)
requires an existing, current index in a writable checkout. A missing, empty, incomplete,
or old index returns the exact `prism index '<path>'` command to run explicitly. It is
not built implicitly by the selected-repository request. Cache clones are refused before
opening a graph client through this path; `read --repo` can still read their source without
an index. Queries rooted in the current repository use the normal auto-index behavior.

## How strong each answer is

Every row from another repository is one of:

| Row | Meaning |
|---|---|
| plain | The other repository's compiler resolved a reference to this symbol |
| `[implements X]` | A Go type there implements the changed interface |
| `[import-scoped]` | Python, Rust, PHP and Kotlin: no compiler pass bound the call. Python, Rust and PHP: it names something the file imported under this package and name. Kotlin: a source pass typed it by the build's classpath |
| `[name match, not resolved]` | A whole-word text match, in a file that imports the package or names the owner type |

Name matching is used for a repository where the compiler pass has not completed or there is no
index, and for symbols and languages with no cross-repository records. The header of such a
repository says `NAME-MATCHED ONLY` and why. Prism does not print "no references" for a repository
it did not analyse.

The `workspaceScope:` line then accounts for every linked repository: resolved, name-matched,
skipped because its manifest does not require the package, stale, not searched.

## What is recorded, per language

| Language | Recorded | Key |
|---|---|---|
| Go | calls, function values, types, variables, constants, struct fields, interface implementers | `go:<import path>#<Type>.<Member>` |
| Java | calls, constructors, type uses, extends and implements | `jvm:<package>#<Outer.Inner>.<member>` |
| TypeScript, JavaScript | calls, `new`, type uses, extends and implements | `npm:<package>#<Class>.<member>` |
| Python | calls through imported names | `py:<module>#<name>` |
| Kotlin | library types named, and members reached through values of those types, typed by the build's classpath (a source pass, not kotlinc) | `jvm:<package>#<Type>.<member>`; a top-level or extension function `jvm:<package>#<name>` |
| Rust | calls through `use` paths | `rs:<crate>#<path>` |
| PHP | calls through `use` imports | `php:<Namespace>#<Class>.<member>` |
| C# | linked checkout: name matches only, with the reason in the header. Through a link server: uses by name and imported namespace | `csuse:<Type.Member>` |
| C/C++, Ruby, Swift | name matches only | — |

Kotlin was measured against compiled bytecode on a 69k-line repository not used while writing the
pass: 90% of its library references found, 95% of the sites it records correct. A lambda over a
standard-library generic call (`list.sumOf { it.x() }`) is not followed.

C# uses in a linked checkout are not compiler-resolved, because that needs restored NuGet packages and a
resolver Prism does not have. `change-impact` searches for the name there, and `prism deps` lists C# as
`unsupported`. An upload to a link server [records them from source](SERVICES.md#c-libraries).

Overloads share a key. TypeScript needs the dependency resolvable (`node_modules`); a package
whose types come from DefinitelyTyped is keyed by the shape of those types, which may differ from
its source. A Java consumer is analysed against a linked library's sources when the library's jar
is not on its classpath.

## Branches and staleness

An index describes the tree that was on disk when it was written, and records that commit and
branch. Before answering from a linked checkout, Prism compares that with what is checked out now,
including uncommitted files, and with the Prism version and the set of linked repositories the
index was built with. If they differ, or the last index run there was not finished, it runs the ordinary incremental index there, within 20
seconds (`PRISM_WORKSPACE_REFRESH=<duration>` or `off`). If that cannot finish, the header leads
with `STALE` and both commits, and a row is shown only while its line on disk still names the
symbol.

The workspace is whatever is checked out. Prism never switches a branch. Two branches of one
repository at once means two directories (`git worktree`), each linked and indexed on its own.

In a Go workspace (`go.work` above the repository, listing it), a consumer is analysed against the
linked checkout, as `go build` does, not against the version its `go.mod` pins.

## Link server

For repositories that are not on the machine at all. Each one's CI runs `prism workspace push`, and the
repository that asks has one line in its `prism.yaml`:

```yaml
workspace_server: https://links.example
```

It also connects what no compiler can: HTTP and gRPC calls, messages and shared tables between
services. Guides: [Link server](LINK_SERVER.md), [Calls between services](SERVICES.md).

## Cache clones in detail

`prism workspace add <git-url>[@ref]` clones into `$PRISM_CACHE_DIR`, else the user cache directory
(`~/Library/Caches/prism/repos` on macOS, `~/.cache/prism/repos` on Linux). It checks out the commit
`ref` names (a tag, branch or commit; the default branch when omitted), indexes it once per commit,
and links it read-only.

A fetched repository is code from elsewhere, so it is indexed **untrusted** by default. Its build
tools do not run: no Maven or Gradle build, no TypeScript or rust-analyzer build scripts, no pinned
Go toolchain, and no Go module downloads (`GOPROXY=off`). The cost is precision: a Go consumer in a
clone is compiler-resolved only if its modules are already in your module cache; otherwise its
sites are name-matched and labelled so. `prism workspace add <url> --trusted` lets the build
tools run for a repository you trust. The choice is recorded for the clone, and `workspace fetch`
keeps it. Any URL git accepts works, including `file://` and SSH. Git runs with your
own credentials and never prompts, so a missing credential fails the command instead of hanging an
agent.

- `prism workspace fetch` re-resolves a branch to its newest commit. A tag or commit stays put.
- `prism workspace remove <id>` unlinks; the clone stays until `prism workspace prune`.
- A clone's answers are compiler-resolved only if its build can run there. Added with `--trusted`,
  a Go consumer whose modules can be downloaded (from the module proxy, or a private one through
  `GOPROXY` and your credentials) is resolved by the compiler; untrusted (the default), only if its
  modules are already in your module cache. One that depends on a library through a local
  `replace => ../lib` cannot build in the cache, so its sites are name-matched, and the answer says
  "NAME-MATCHED ONLY". No `npm install` or Maven build is run in a clone, so TypeScript and Java
  consumers there are name-matched.
- Answers print a clone's files with absolute paths under a line saying they are read-only
  reference source. `prism read --repo <id> <file>` reads them.

## Limits

- Repositories that are neither linked nor uploaded are not covered, and the answer says so.
- Calls between services (HTTP, gRPC, queues) need a [link server](SERVICES.md): linked checkouts are not
  searched for them. Reflection and dependency injection between repositories are not found.
- Cache clones have no size cap; prune them by hand. A clone has no dependencies installed, so
  TypeScript and Java consumers in a clone are name-matched.
- The graph explorer shows one repository's index: other repositories are single nodes (and
  listed sites in change impact). Double-clicking a linked checkout or cache clone, or its
  "Open its graph" button, starts `prism graph` for it in a new tab; it stops with the first one.
  Link-server repositories have no local copy and cannot be opened.
