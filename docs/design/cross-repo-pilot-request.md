# Pilot request: cross-repository context

Status: draft for the enterprise, 2026-12-24. Plan: [cross-repo-boundaries.md](cross-repo-boundaries.md).

## What the pilot is for

Prism will tell an agent working in one repository which other repositories call its APIs, read
its messages or share its tables. Before that is built for 20,000 repositories, a small set must
show three things:

1. How many of the real links between repositories Prism finds, and how many it gets wrong.
2. What the server costs to run on Azure Blob Storage: memory, start time, answer time.
3. Whether design and requirements agents choose the right repositories when given this data.

## What we ask for

### 1. A set of 50 to 100 related repositories

One business area is best: services that call each other, the libraries they share, and at least
one mainframe program if the area has one. Unrelated repositories teach nothing here.

Please include, if the area has them:

- Java services (Spring), .NET services (ASP.NET) and Node services
- at least two shared libraries used by several of the services
- one program or job on the mainframe that the Java side reaches through MQ, CICS or DB2
- any Go, Rust or Python service

### 2. For each repository, a build that resolves dependencies

Prism's accurate results come from the compiler. The index step needs what a normal CI build
needs: Maven or Gradle with access to your artifact repository, `npm ci`, `dotnet restore`. A
repository that cannot build in CI still indexes, with name-based results, and we will report it
separately.

### 3. How a service finds another service

This decides how many calls Prism can link. A call to `${ACCOUNTS_URL}/accounts/{id}` links only
when Prism knows which repository `ACCOUNTS_URL` is. Please tell us which of these you use, and
where it is written down:

| How | What we need |
|---|---|
| API gateway (Azure API Management or other) | An export of routes to backends |
| Service registry or Kubernetes service names | The naming rule from service name to repository |
| Configuration files or a configuration server | Where base URLs are set, per environment |
| OpenAPI, AsyncAPI or protobuf files | Where they live: in each service, or in a shared repository |
| Queue and topic names | Where they are declared (code, configuration, infrastructure files) |

If none of these is dependable, a hand-written table of service name to repository for the pilot
set is enough to start.

### 4. A list of links you already know

For 20 to 30 of the repositories, a list from the people who own them: "service A calls service
B's `GET /accounts/{id}`", "job J writes table T, service S reads it". This is the answer key.
Without it we can count the links Prism finds but not the ones it misses.

### 5. Ten real tasks

- 4 coding tasks that changed an API, a message or a table used by another repository
- 3 design tasks: "which systems does this change touch"
- 3 requirement or feature write-ups that needed knowledge of other repositories

For each: the request as it was given, and what the right answer turned out to be (the merge
requests, or the list of repositories touched).

### 6. A place to run it

- One Azure Blob Storage container and one small AKS deployment (or a VM) for the link server.
  Two replicas, 4 GB of memory each, is enough for the pilot.
- A GitLab CI job template we can add to the pilot repositories. It runs `prism index` and
  `prism workspace push` on the default branch.
- For access control: whether a GitLab group token per group is acceptable for the pilot. The
  per-user access check against GitLab comes in the first release and can replace it.

## What leaves your network

Nothing. The link server runs in your Azure subscription. CI jobs upload to it. It stores, for
each repository and commit: the names of what the repository declares and uses, with file, line
and the one source line at each use. It does not store source files.

## What you get back

- Link recall and precision on the pilot set, per language and per kind of link.
- Server memory, start time and answer time on your Azure storage.
- For the ten tasks: what the agent was given and whether it chose the right repositories.
- A list of what did not link and why (unknown base URL, unsupported framework, no build).

## Not in the pilot

- Text search across repositories.
- .NET shared-library references across repositories. ASP.NET routes and HTTP calls are in.
- Scanning container images or operating-system packages.
