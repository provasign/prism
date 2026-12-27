[Prism](../README.md) / Graph explorer

# Explore a codebase

[Controls](#controls) · [Change impact](#change-impact) · [Libraries and crypto](#libraries-and-crypto) · [Vulnerability](#vulnerability)

Start in the root of a trusted checkout. For unfamiliar projects, review the [trust settings](SETUP.md#security-and-privacy) first.

```sh
prism graph            # opens http://127.0.0.1:8787/ in the browser
prism graph --no-open --port 9000 path/to/repo
```

`prism graph` serves an interactive view of the indexed graph on localhost until you press Ctrl+C.
It opens on the **Code** view: the repository's packages and the dependencies between them.
The page opens at once. While the index is built or brought up to date it shows the step, a
progress bar and the time spent, and the graph when the index is ready; **Re-index** shows the
step it is on.

## Controls

| To | Do |
|---|---|
| Drill down: directory → files → symbols → callers, callees and members | Double-click a node |
| See the call and type-use sites behind a dependency | Click a link |
| Find a symbol, file or directory anywhere in the index | `⌘K` or `/` |
| Show a symbol's change impact | `i`, or Shift+Enter in search |
| Include test files | Turn on **Tests**, or pass `--tests` |
| Re-index changed files | **Re-index** |
| See third-party libraries: which unit and library depends on which, and why one is in the build | **Libraries** |
| See a library's SBOM entry (license, version evidence, purl) and the code that uses it | **Libraries**, then a library; its **Code** tab opens each site in the graph or its change impact |
| See the cryptography: assets by type, weak ones marked, and where the code uses each | **Crypto**, then an asset; each code site opens in the graph (its callers and callees) or its change impact |
| Check whether the code calls a function an advisory names | **Vulnerability**, then the library and the function |
| Download the SBOM or CBOM (the CycloneDX files `prism sbom` and `prism cbom` write) | **SBOM** or **CBOM**, top right |

A link marked **calls via interface** or **calls a passed function** is code that may run there, not
a dependency: the caller does not name it.

## Change impact

In the Prism repository, search for `parseBOMArgs`, choose **Change impact**, enable **Tests**, and select **+1 hop**. Open **Edit sites** to see the lines in each file.

[![Prism shows two command callers and three tests around parseBOMArgs.](images/prism-change-impact.png)](images/prism-change-impact.png)

The nodes with orange rings call the parser directly. The outer ring shows what else could be affected. Open **Summary** to check which repositories Prism could read.

**Change impact** lays the symbol's `prism change-impact` answer onto the graph:

- the declaration at the centre
- the overrides and implementations that change with it
- every edit site, with its call line
- optionally, the callers one or two hops further out (reached, not edit sites)

It shows whether the answer is complete for the repository, and can copy the site list. A change
with more than 60 edit-site declarations is drawn one node per file.

## Libraries and crypto

Open **Libraries** to see which build units depend on a package. In this TypeScript example, five services use the same version of `jose`. Its panel combines the lockfile entry with the signature algorithms and source locations.

[![Five services point to jose. The right panel includes its version, license and cryptography.](images/prism-libraries.png)](images/prism-libraries.png)

Switch to **Crypto** and choose the RSA signature algorithm. Three functions use it. Open one of them to inspect its callers before changing token verification.

[![The RSA asset connects to token verification in billing, reports and the API gateway.](images/prism-crypto.png)](images/prism-crypto.png)

Read the [SBOM guide](SBOM.md) for dependency evidence and the [CBOM guide](CBOM.md) for algorithm detection and provider prerequisites.

## Vulnerability

**Vulnerability** takes a library and, optionally, a function or method of it, as an advisory
names them (`golang.org/x/crypto` and `bcrypt.GenerateFromPassword`; `ObjectMapper.readValue`;
`Regex::new`). A type or a package matches every member of it. It draws:

- the library at the centre, with the version in the build
- the functions named
- the functions in this repository that call them, each with its call line
- optionally, the callers one or two hops further out

The panel says which of four cases holds: the repository calls it, only tests call it, the
library is in the build with no call recorded, or the library is not in the build. Each linked
checkout gets the same answer in one row, and opens on the same check. A link server is asked
by exact symbol key, so it is asked when a repository here references the function or when you
enter the key (`go:golang.org/x/crypto/bcrypt#GenerateFromPassword`).

What it does not see:

- a call another library makes into the vulnerable function
- a call through reflection, or under a name the library re-exports
- whether the version in the build is one the advisory lists: it shows the version; you compare
- calls in a language whose sites are not compiler-resolved (it names the language)

The command-line form is `prism deps <library> --sites` and `prism deps --symbol <key> [--server .]`.

The page is self-contained: it loads nothing from the network, and the server answers loopback
requests only.
