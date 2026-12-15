# Contributing to forecourt-sim

Thanks for your interest. This page links instead of duplicating: the
operational detail lives in RUNBOOK.md, the architecture in
ARCHITECTURE.md and the hard rules in AGENTS.md.

## What you can run with

- Only Go (any machine): `go test ./...` and `gofmt -l .` - the module
  has zero dependencies, so a plain Go toolchain runs the full unit and
  contract suite anywhere.
- Go plus Node: the TypeScript client suite, `cd clients/typescript &&
  npm ci && npm test`, about 15 seconds.
- Docker (any engine, local or remote): the full gates - `make check`
  must print CHECK-OK (about 90 seconds) and `make clients` (about 30
  seconds); `make compose-up` starts the station front door. Every make
  target honours `ENGINE=<context>`.

## Before you propose a change

1. Write the failing test first; RUNBOOK.md Task 16 is the local
   discipline (test-first, micro commits, conventional prefixes
   feat/fix/docs/chore/refactor/test).
2. Run the gates you can from the list above; `make check` must print
   CHECK-OK on the committed HEAD before any push.
3. Keep one pull request to one topic; the subject is conventional; no
   attribution trailers (no Co-authored-by and similar lines).

## Fork pull requests and CI

Pull requests from forks run no CI from this workflow by design:
the fork guard in .github/workflows/ci.yml skips fork PRs in every
job, and the durable control is the publication procedure in the
repository's AGENTS.md. The rationale comment sits at the top of
each job in ci.yml.

## Reporting issues

Include the version (`forecourt-sim --version`), the exact command and
its output, and for station misbehaviour the stderr JSON lines (the
operation log), a transcript if you have one, the seed and clock mode,
and the ports involved (the RUNBOOK port table). Never expose listeners
beyond loopback: the control plane has no authentication.

## License

By contributing you agree your changes are licensed Apache-2.0, the
repository's license (LICENSE, NOTICE).
