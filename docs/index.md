# forecourt-sim documentation

Every page is plain Markdown; the contract pages carry the message
reference for each schema under contracts/v1.

## Getting started

- README.md: what this is, the honesty table, the docker one-liner.

## Contract reference (v1)

One page per schema in contracts/v1, plus the tank gauge wire:

- common.md: envelope, response and error shapes
- station.md: the station document (products, tanks, fuelling points)
- controller.md: controller messages, states, presets, transactions
- dispenser.md: standalone dispenser messages
- payment.md: semi-integrated card terminal and QRIS messages
- printer.md: ESC/POS subset and the rendered receipt record
- control.md: the HTTP control plane (clock, faults, actions, snapshots,
  reset, oracle, recordings)
- recorder.md: transcript record kinds and the replay report
- atg.md: the tank gauge serial wire (the public Veeder-Root format,
  not a contracts/v1 schema)
- fsc.md: the FSC3000 command line and computer format retrieval (the
  public guide surface, not a contracts/v1 schema)

## Profiles and faithfulness

- profiles.md: the profile file format
- faithfulness-matrix.md: generated table of every profile, its status
  and the faithfulness level of each claim

## Tank gauge

- stage-b-atg.md: the stage B gauge listener, implemented; the wire
  reference is contract/atg.md

## Clients

- clients/python: standard-library-only Python client
- clients/typescript: typed TypeScript client (node >= 22)

## Packaging

- Dockerfile: multi-stage build on golang:1.25-bookworm, scratch runtime
- compose.yaml: one station, four pumps, three tanks
- Makefile: container-only targets (test, vet, build, check, clients)
