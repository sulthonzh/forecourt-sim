# forecourt-sim - agent rules

## Scope
Open-source forecourt simulators: the own-contract surfaces
(station, controller, dispensers, payment, printer), the
byte-faithful tank gauge (docs/contract/atg.md) and the fleet
controller command line (docs/contract/fsc.md).

## Where everything is
- RUNBOOK.md: every task, the exact commands and expected outputs.
  Read it before inventing a command; every entry is verified.
- ARCHITECTURE.md: the system map, the invariants, the resilience
  patterns and the honest approximation list.
- docs/contract/: the wire reference, one page per surface.
- docs/index.md: the one-line map of every document.

## Hard rules
- Go 1.23+, standard library only. No third-party imports, no CGO, no
  native dependencies. Adding a dependency means reverting it.
- Builds and tests run ONLY in containers (docker), never with a host
  toolchain. The Makefile ENGINE variable is optional: unset, the
  targets use the current docker context; set ENGINE=<context> to pin
  an engine when the current context is not the one you want. Pipe
  the tree in:
  tar -c --exclude .git . | docker run -i --rm
  golang:1.27-bookworm sh -c 'mkdir -p /w && tar -x -C /w && cd /w &&
  go test ./...'. Use git archive HEAD to verify committed state.
- Test first: see every package's tests red before the implementation
  turns them green. A compile failure counts as red.
- Money is integer minor units (IDR). Volumes are integer milli-litres.
  Never floats for amounts.
- Device interfaces and the control plane are separate listeners with no
  route between them. A device port must never answer a control
  operation; tests assert this.
- No em dash, no en dash, no section sign in any file or commit message.
  internal/style enforces it in go test ./...
- Commits: lowercase conventional prefixes (feat:, fix:, docs:, test:,
  chore:), micro commits, one verified increment each, pushed when green.
- Vendor facts live in profiles/ as data with citations. Never copy
  vendor text into code or docs; quote nothing from a vendor document.
- Visibility: the repository stayed private until the founder decided
  to publish it (2026-12-23, decision FD-13); see Publication.

## Publication
Status of 2026-12-23: published, by the founder's decision (FD-13,
recorded the same day). The steps below ran in that order. The text is
kept as the procedure it was, with the push-scope gate corrected to
what was meant and done.

Publishing the repository is the founder's call. Merge the stage
branch while the repository is still private, then: retire the runner
registration and confirm the repository's runner list is empty, then
flip visibility, then merge the runner switch. That order never leaves
the engine reachable from a public repository and never spends hosted
minutes on a private one.

The steps in that order:
- retire the self-hosted runner registration for this repository
  (unregister it from the engine). With no runner listening for this
  repository, no workflow file a fork ships can ever land on the
  engine, whatever it declares;
- the runner switch, merged after the visibility flip: every CI job
  moves from the self-hosted runner list to ubuntu-latest, and
  .github/actionlint.yaml drops the self-hosted runner label pin.
  Public repositories ride the hosted minutes, and the engine runners
  must never serve pull requests from a public repository, because a
  fork carries its own workflow file.

Four flip gates, recorded by the round-4 rehearsal (these
refine the runner-switch bullet above; the odoo job and the
actionlint label pin are its two named exceptions):

- History-scan gate: the CI secrets job (gitleaks over the full
  history) must be green on the commit the flip publishes. A gitleaks
  hit is a stop and a fix, never an ignore.
- Push scope: every remote ref. Whatever the remote holds at the flip
  becomes public with the repository, so every branch and tag is
  scanned before the flip, not main alone. The round-4 rehearsal
  wrote this gate as main-only and named two stale branches
  (fix/round3-resolve-wave, renovate/typescript-7.x) that no longer
  exist; at the flip the remote also held three live Renovate branches
  and the tag v0.1.0-test.1, all scanned.
- The odoo-integration job stays self-hosted at the flip: its engine
  dependency (the docker socket mount) is real, so the runner switch
  moves the remaining ci.yml jobs AND .github/workflows/release.yml
  to ubuntu-latest while odoo-integration retains
  runs-on: [self-hosted, Linux, X64, svr1]; the job skips via the
  repository Actions variable odoo_integration_disabled set to true
  (a planning-time skip: never queued on a retired runner, never run
  on a hosted one; unset, the job runs on the engine runner as
  always); the flip no longer breaks it. .github/actionlint.yaml
  KEEPS its labels: ["svr1"] pin: the odoo job's self-hosted runs-on
  stays, and dropping the pin would leave actionlint failing the go
  job's workflow lint on the unknown label at the flip.
- The private vulnerability reporting channel is enabled on flip
  day: the feature is public-repository-only (the API returns 404
  on private repos, parent-verified during the wave), so the
  enablement cannot land while the repository is private. At the
  flip: Settings -> Code security -> Private vulnerability
  reporting (or the API PUT
  repos/sulthonzh/forecourt-sim/private-vulnerability-reporting,
  admin access), verified with the GET readback; SECURITY.md
  already documents the channel and the response SLA.
