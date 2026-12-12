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
- The repository stays private until the founder decides to publish.

## Publication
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
