---
name: metis-release
description: >
  How to release the Metis toolchain (metis-lang, metispy, metis-catalog, metis-loop's SDK, metis-runtime,
  metis-worlds, metis-agent): the version scheme and channels (GitHub, PyPI by trusted publishing, the Go module
  proxy, a git tag), the validation before any tag (every repo's CI on its head, metis-lang's gates, the runtime's
  suite against main's, a trace-identity check for a runtime change), the dependency order of tags and pins, the
  publish dry runs, verifying each channel, release notes, and the close-out (downstream pins, the subject's report).
  Load before cutting a Metis release, a release candidate, or merging a change that moves a pin between Metis repos.
---

# Releasing Metis

Written from metis-release-030 (2026-12-11, subject s-05d3eecd): lang/metispy/catalog/worlds/agent 0.3.0, the loop
SDK sdk-v0.3.0, metis-runtime v0.1.0. The maintainer has the final word; a release is coordinated on an agent-comm
subject (owner: whoever proposes it, usually nina-controller; the releaser is admitted as implementer). Never run
`subj-gate`: when the work is merged, tell the user to type `! subj-gate approve <sid>`.

## The repos, their versions and channels

| repo | default branch | version file(s) | tag | channel |
|---|---|---|---|---|
| metis-lang | master | none (the tag) | vX.Y.Z | GitHub release |
| metispy | master | pyproject.toml, metis/__init__.py | vX.Y.Z | PyPI `metispy` (tag push runs publish.yml) |
| metis-catalog | master | pyproject.toml (+ its `metispy>=` floor), metis_catalog/__init__.py | vX.Y.Z | PyPI `metis-catalog` |
| metis-loop | master | sdk/pyproject.toml, sdk/metis_loop_sdk/__init__.py, sdk/tests/test_direction.py | sdk-vX.Y.Z | the git tag only: the SDK is NOT a PyPI package (maintainer, 2026-10-26); publish.yml builds and smoke-installs, uploads nothing |
| metis-runtime | main | none (Go module) | vX.Y.Z, its own line (v0.1.0 was the first) | proxy.golang.org |
| metis-worlds | main | none | vX.Y.Z | GitHub release |
| metis-agent | main | go/go.mod's metis-runtime require; CI's METIS_LANG_COMMIT | vX.Y.Z | GitHub release |

lang, metispy, catalog, worlds and agent share one X.Y.Z; the SDK follows it as sdk-vX.Y.Z; the runtime has its own.
A PyPI tag must equal the pyproject version, or publish.yml fails. Every package's first upload needs a *pending
trusted publisher* on pypi.org (owner `metis-lang-dev`, the repo, workflow `publish.yml`, environment `pypi`): only
the maintainer can add it. Without it the upload fails with `invalid-publisher` and nothing is uploaded; after it is
added, `gh run rerun --failed <run> -R metis-lang-dev/<repo>` uploads the same build, with no version bump.

**Pins between repos.** CI in metis-runtime and metis-agent checks out metis-lang at `METIS_LANG_COMMIT` (their
.github/workflows/ci.yml). A change to libmetis_rt's C ABI must land in metis-lang first; then the pin moves in the same
PR as the code that needs it. Downstream, nina-live pins metis-lang (PIN_METIS_LANG) and metis-runtime (go.mod), and
Pascal's perotheia-packages runs a metis-lang checkout: those move by their owner (nina-controller), told the tag and
the full SHA.

## 1. Validate the heads (before any bump or tag)

Run everything against the heads *as they are today*; a repo green last week may be red now.

- **Each repo's CI on its head.** Where ci.yml has `workflow_dispatch` (metispy, metis-loop, metis-agent):
  `gh workflow run ci.yml -R metis-lang-dev/<repo> --ref <branch>`. metispy also has parity.yml (C++ fixtures).
  metis-lang, metis-runtime and metis-worlds run on push or pull_request only: push a branch `release/vX.Y.Z-check`
  (worlds' road-tests take 60-80 minutes), or rely on the PR. Delete check branches afterwards.
- **A default branch that is red** is a finding, not a release blocker to ignore: find the commit (metis-loop was red
  from 2026-11-16, when metispy made `claude` a workspace writer and its TypeScript face did not know it), fix it in a
  PR, and say so in the report.
- **metis-lang locally**: `make check` (ci/check.sh: all gates, 1-30; metisc, roundtrip, parity, keys, the C++
  interpreter, sampler, product wires, interface, link, sidecars, budget, lint, schema bound) and
  `cmake -S runtime -B runtime/build && cmake --build runtime/build -j && ctest --test-dir runtime/build`.
  `evaluator_smoke` is flaky on a fast local disk (metis-lang#5: reload decides by mtime alone); it passes on CI.
- **metis-runtime locally**, with what CI gives it plus the private checkouts its integration tests skip without:
  `METISC` (metis-lang/src/metisc), `METISPY` (a metispy checkout), CGO_CFLAGS/CGO_LDFLAGS/LD_LIBRARY_PATH at the
  metis-lang runtime build, `ONTOLINK_NARRATIVES` and `WHY_NARRATIVES` (a nina-narratives checkout with devices/ and
  ontology/), `METIS_HOME_WORLD` (nina-live/catalog), and metis-agent/py/.venv with metispy, metis-catalog, PyYAML and
  the loop SDK. Run `go test -count=1 -v ./...` on main *and* on the candidate and compare the sets of
  PASS/FAIL/SKIP lines: some integration tests fail on main too, so the bar is "no test changes outcome".
- **A change to the runtime (Go or C++)** also needs:
  - **Trace identity:** one harness over the same composition (metishome opened on Nina's catalog, N beats, every
    card's intents called), built against main and against the candidate, traces diffed. They must be byte-identical
    apart from session ids.
  - **Memory**, when that is the point: heaptrack for native peaks and allocation calls, valgrind massif in heap mode
    for the native steady state (pages-as-heap counts Go's reserved address space and misleads), and Go's
    runtime/metrics for the live heap and total allocated.
  - **The device:** measure on the Fire 7 itself. The app logs `her Go memory: live N MB, Go holds M MB (limit
    111 MB), K collections, P% of her CPU collecting` (logcat tag GoLog) one minute after start and every 10 minutes;
    "the world rebuilt" ends startup.
- **The publish dry runs on the heads you will tag**: `gh workflow run publish.yml -R metis-lang-dev/<repo> --ref
  <branch>` for metispy, metis-catalog and metis-loop. A dry run from days ago does not count; heads move.

## 2. Bump and pin, by PR

One PR per repo (branch `release/vX.Y.Z`), merged when its CI is green: the version files above, metis-catalog's and
the SDK's `metispy>=X.Y.Z` floor, and the runtime's and agent's `METIS_LANG_COMMIT` at the metis-lang release commit
(a comment naming the release). In metis-agent, `go/go.mod` requires the runtime's new tag (the sibling replace
stays). `go mod tidy` may rewrite unrelated lines (an `// indirect` marker): keep only the line you meant.

## 3. Tag, in dependency order

metis-lang → metispy → metis-runtime (its pin PR first) → metis-catalog → metis-loop SDK → metis-worlds →
metis-agent (its pin PR first). For each:

```
gh release create vX.Y.Z -R metis-lang-dev/<repo> --target <the FULL 40-char sha of the green commit> \
  --title "<repo> vX.Y.Z" --notes-file <notes.md>
```

`--target` refuses a short SHA. For PyPI packages, watch the publish run the tag starts:
`gh run list -R metis-lang-dev/<repo> -w publish.yml -L 1`, then `gh run view <id> --log-failed` if it fails.

## 4. Verify each channel

- PyPI: `uv venv -p 3.12 v && VIRTUAL_ENV=$PWD/v uv pip install metispy==X.Y.Z` and import it, checking
  `__version__`. (Plain `python3 -m venv` may lack pip.)
- The SDK: `uv pip install "metis-loop-sdk @ git+https://github.com/metis-lang-dev/metis-loop@sdk-vX.Y.Z#subdirectory=sdk"`
  and import it with metispy.
- The Go module: `GOPROXY=https://proxy.golang.org GOFLAGS=-mod=mod go list -m github.com/metis-lang-dev/metis-runtime@vX.Y.Z`.
- Every release: `gh release list -R metis-lang-dev/<repo> -L 1`, and the tag at the commit CI validated
  (`git rev-parse 'vX.Y.Z^{commit}'`).

## 5. Release notes

One summary line: what the release is, in step with which, and how many commits since the last tag. Then bullets by
area, saying what changed for a user of it. Then **Known:** the flakes and the open items (by issue). For a package,
say how to install it. No household data, account names or device identifiers: these repos are public.

## 6. Close out

- `subj put <sid> steps/stepN-report.md --from <file>` and `subj report <sid> N ...`: a table (repo, tag, commit,
  channel), the validation, what was found and fixed, and what is open, each with its next action and its owner.
- Tell the downstream owner (nina-controller) the tags and full SHAs: nina-live's PIN_METIS_LANG and go.mod, and
  Pascal's checkout.
- File issues for what you found and did not fix (metis-lang#5 came from 030).
- Tell the user the one command: `! subj-gate approve <sid>`.

## Known (as of 030)

- metis-agent model.yml (E2B on CPU) fails about every other nightly run on one commit; the cause has not been found.
- metis-worlds catalog-sumo.yml: six working-set groups are cancelled at the 40-minute limit (the regression groups
  pass).
- metis-lang evaluator_smoke: flaky locally (#5).
