# Plan: split the Metis rules runtime out of metis-agent

**Status: proposal for the maintainer's review. No code moves until it is approved.**
Base: metis-agent main `abd63d1`; nina-live main `cc09361`.

## Why

This repository holds two products:

1. **The rules runtime:** the Metis runtime over cgo, the per-domain rule driver, the hosts, the home's rule engine as a
   library, the ontology director gate, and the link between separately certified images. **Nina deploys only this.**
2. **A small-model agent:** Gemma E2B through llama.cpp as the narrator in front of the runtime, with its own agent core,
   console, narration, Python development stack and paper ("Small Models, Certified Behavior"). Nina uses none of it:
   her voice is Gemini Live, her agent core is pi (`sky-valley/pi`, Go), and Metis decides through the runtime above.

The name says "agent", so readers take this repository for where Metis meets the agent core. It isn't: that
integration lives in nina-live (`core/`, `tasks/`, `dialoguegate/`). Splitting makes the dependency say what it is.

## The cut

The dependency graph splits cleanly. No runtime package imports anything from the agent side.

| Moves to **metis-runtime** | Imports | Size (Go, non-comment lines) |
|---|---|---|
| `go/pkg/metishome` | dagent, host, rt, semantic-world | 2,525 |
| `go/pkg/ontolink` | metishome, portlink | 3,673 |
| `go/pkg/portlink` | rt | 1,778 |
| `go/internal/dagent` | catalog, host, rt | 11,863 |
| `go/internal/host` | rt, semantic-world | 3,248 |
| `go/internal/rt` (cgo, `metis_rt.h`) | repltools | 1,481 |
| `go/internal/catalog` | none | 825 |
| `go/internal/repltools` | none | small |
| `go/internal/workspace`, `go/cmd/metis-home` (the home as a named runtime for a Claude Code session) | host, metishome | small |
| `docs/RUNTIME-BINDING.md`, `docs/RUNTIME-PARITY.md`, `go/pkg/metishome/*.md` | | |

**Stays in metis-agent:** `go/internal/{agent,llm,narr,kernel,rack,intent,wire,console,domemu,gputest}`,
`go/cmd/{metis-agent,llmbench,episodes,domemu,v3say}`, `go/tools/parity`, `py/`, `console/`, `plugin/` (the Claude
Code plugin), `paper/`, `third_party/llama.cpp`, and the other docs.

**The agent side's imports of the runtime** are `catalog`, `dagent` and `repltools` (from `internal/agent`,
`cmd/llmbench`, `cmd/metis-agent`, `cmd/episodes`). A module can't import another module's `internal/`, so these three
become public in metis-runtime: `pkg/catalog`, `pkg/dagent`, `pkg/repltools`. `host` and `rt` stay internal there:
nothing outside the runtime imports them.

## The new repository

- `metis-lang-dev/metis-runtime`, Apache-2.0 like metis-agent, Go module `github.com/metis-lang-dev/metis-runtime`
  (at the root: it is Go only).
- Layout: `pkg/{metishome,ontolink,portlink,dagent,catalog,repltools}`, `internal/{host,rt,workspace}`,
  `cmd/metis-home`, `docs/`.
- **History kept:** made with `git filter-repo --path ... --path-rename go/:` from metis-agent, so `git log` and
  `blame` of every moved file go back to its first commit.
- `go.mod` requires `metis-worlds/libs/semantic-world/go` by version. metis-agent's `replace ../../metis-worlds` is a
  development convenience; nina-live already requires semantic-world by version.
- CI: `go vet` and `go test ./...` with metis-lang's runtime headers and library (the cgo flags the plugins'
  workflows already set).

## Consumers

| Repository | Change |
|---|---|
| **nina-live** | The only direct Go importer: 14 files import `metishome` (13) and `ontolink` (1). Change the import path, `go.mod` and `go.sum`; `scripts/persona-build.sh` lists `perotheia-packages/metis-runtime` among the sibling checkouts; `docker/context.sh` reports its version. |
| nina-ha-plugin, nina-google-plugin, nina-communication-plugin, nina-ha-integration (acasa) | Only `// indirect` through nina-live: `go mod tidy` after nina-live's bump. |
| metis-agent | Requires metis-runtime; its own imports of `internal/{catalog,dagent,repltools}` become `metis-runtime/pkg/...`; the moved packages are deleted. |
| nina-narratives, plugins' `certify.yml` (`PIN_METIS_AGENT`) | **No change in this step.** They pin metis-agent for its **Python** (`metis_agent.runtime.feed`, `service`, `trace`, the loop's venv), not its Go. |
| metis-worlds (73 references) | No change: they use metis-agent's Python and models (the agent side). |
| metis-lang specs (`15-…`, `20-…`) | Wording: "as metis-agent implements it" becomes metis-runtime where it means the runtime. |

## Builds that work without a module proxy

Nina's builds run with `GOPROXY=off` (`GOFLAGS=-mod=mod`) against sibling checkouts and the module cache. The new
module must be reachable the same way:
- Machines: `persona-build.sh --pull` clones `perotheia-packages/metis-runtime`.
- Docker: the build context script carries the new checkout as it carries metis-agent's today.
- CI: the workflows that check out metis-agent for Go check out metis-runtime instead.

## Work in flight

Codex's two drafts touch only runtime files, and both move with it:
- metis-agent#1 (choice port): `internal/dagent/tick.go`, `internal/rt/rt.go`, `pkg/metishome/{choice.go,choice_test.go,CHOICE.md,metishome.go}`;
- metis-agent#2 (proposal journal), branch `adopted/proposal-journal`.

**Order:** merge or rebase those two first, then split. A branch not merged by then is re-applied to metis-runtime
with `git format-patch` and the same path renames (`go/internal/x` → `internal/x`; `go/pkg/x` → `pkg/x`; the three
packages made public → `pkg/x`).

## Steps

| # | What | Effort | Risk |
|---|---|---|---|
| 1 | Create `metis-lang-dev/metis-runtime` from a filter-repo of metis-agent; make `catalog`, `dagent` and `repltools` public; `go.mod`; CI green | 1–2 h | low: a mechanical move, history kept |
| 2 | metis-agent: require metis-runtime, update its imports, delete the moved packages; its build and tests green | 1 h | low |
| 3 | nina-live: the import path (14 files), `go.mod`, `persona-build.sh`, `docker/context.sh`; `./build.sh test ./...`; the image hash unchanged (the rules don't change) | 1 h | medium: cgo flags and builds without a proxy |
| 4 | `go mod tidy` in the plugins and acasa; their CI | 30 min | low |
| 5 | Redeploy Pascal from main; Nina starts, and the plugins are ready | 15 min | low |

Acceptance: every repository's tests and CI green; `image.golden` unchanged; Nina on Pascal runs the new build with
the same behaviour; `git log --follow` on a moved file in metis-runtime reaches its first commit.

## Later, not in this split

metis-agent's Python mixes the same two sides: `runtime/`, `service`, `trace` and the director are the runtime's,
while `gemma4`, `narrator` and `llm` are the agent's. Moving the runtime's Python next to metispy (or into
metis-runtime's `py/`) would let nina-narratives and the plugins' certification stop pinning metis-agent. That is a
separate plan once the Go split has landed.

## Decision requested

1. Approve the new repository `metis-lang-dev/metis-runtime` (the name, public, Apache-2.0).
2. Approve the order: land or rebase Codex's metis-agent#1 and #2, then steps 1–5.
