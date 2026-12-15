# forecourt-sim documentation

One line per document, tagged by audience. Every page is plain
Markdown.

## The two doors

- README.md: what this is, the honesty table, the three-command start
  (every reader).
- RUNBOOK.md: every task with the exact command and the expected
  output, plus the troubleshooting list (the human operator and the
  AI agent with a shell).
- ARCHITECTURE.md: the system map, the invariants, the ten
  resilience patterns, the honest approximation list (the integrator
  and the contributor).
- bounds.md: every resource bound: the name, the shipped default,
  the unit and the past-bound behavior (the integrator and the
  operator).
- AGENTS.md: the hard rules and the publication procedure (any agent
  working in the repository).
- CONTRIBUTING.md: how to propose changes: what runs with Go, Node
  or Docker, and the fork-CI note (the first outside contributor).
- NOTICE: the legal disclaimers and the vendor catalogue.

## Contract reference (v1)

One page per schema in contracts/v1, plus the two public wire
formats:

- common.md: envelope, response and error shapes
- station.md: the station document (products, tanks, fuelling points)
- controller.md: controller messages, states, presets, transactions
- dispenser.md: standalone dispenser messages
- payment.md: semi-integrated card terminal and QRIS messages
- printer.md: ESC/POS subset and the rendered receipt record
- control.md: the HTTP control plane (clock, faults, actions,
  snapshots, reset, oracle, recordings, metrics, rate limit)
- recorder.md: transcript record kinds, the replay report and the
  proxy resilience
- atg.md: the tank gauge serial wire (the public Veeder-Root format)
- fsc.md: the FSC3000 command line and computer format retrieval
- versioning.md: the version policy: the product semver, the wire v
  freeze and the breaking-change rule (every reader)

## Profiles and faithfulness

- profiles.md: the profile file format
- profiles-guide.md: which profile to pick per class, the vendor
  twins, and the single-citation risk list (the integrator)
- faithfulness-matrix.md: generated table of every profile, its
  status and the faithfulness level of each claim (CI fails when it
  drifts)

## History

- stage-b-atg.md: the stage B gauge listener status; the wire
  reference is contract/atg.md

## Clients

- clients/python/README.md: standard-library-only Python client
- clients/typescript/README.md: typed TypeScript client (node >= 22)

## Packaging

- Dockerfile: multi-stage build on golang:1.27-bookworm, scratch
  runtime
- compose.yaml: one station, four pumps, three tanks
- Makefile: container-only targets (test, vet, fmt, build, matrix,
  doccheck, check, clients, compose-up, compose-down, odoo-integration)
