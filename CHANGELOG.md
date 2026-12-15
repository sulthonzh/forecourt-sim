# Changelog

All notable changes to forecourt-sim are documented in this file.
The format follows Keep a Changelog; the product version is the git
tag, stamped into the binary and reported by /healthz and --version
(the policy: docs/contract/versioning.md).

## [Unreleased]

The private-development period, in the order the waves landed:

- Added: the conformance wave: the wire contract v1 frozen under
  contracts/v1/ and the generated faithfulness matrix as a CI gate.
- Added: the semantics wave: the surface behaviors closed and pinned
  by the oracle report, the recording proxy and replay equality.
- Added: the SDK hardening wave: the Python and TypeScript clients
  hardened to the frozen schemas with typed errors, deadlines and
  frame guards.
- Added: the release train: the product version stamped at link time,
  the goreleaser archives with checksums, the tag-triggered release
  workflow with the artifact-execution smoke, the gitleaks
  full-history job and the CI-as-product legs.
- Added: the surface-hardening wave: docs/bounds.md as the bounds
  policy with a style guard, wall-clock idle deadlines on the
  single-session ports, the printer line, receipt and file caps, the
  control connection cap with the deadline-drop counter, the
  transcript and ledger stop-and-signal ceilings with surfaced write
  errors, activity and drop counters for every exposed surface, the
  request-id echo and HEAD probes on the control plane, the
  digest-pinned toolchain images with hardened compose, typed
  constants for the wire error codes, and the python wheel license
  mirror with the client frame-cap notes.
- Added: the attestation and claims wave: the profile conventions
  (faithfulness on non-behaviour facts, mirror hosting, parameter
  keys), the citation normalization batch, the matrix device column
  and transport sources, the claim extensions (TLS2 error frame and
  layout scoping, the HLD implementing clause, the escape reword),
  the profile selection guide with the single-citation risk list,
  the fp citation re-points, the socket CF and wire-branch test
  batch, the alarm history display row now printing the product
  name, and the CF abort and pacing whitespace handling unified to
  one bare-input rule.
- Added: the audience-files wave: the SPDX identifier pass over
  every source file, the NOTICE attribution stanza and the
  model-level FSC3000 and ESC/POS lines, the metrology cross-refs
  on the measurement-adjacent contract pages, CONTRIBUTING.md, the
  first-sale examples in both clients with CI legs, the issue and
  pull request templates, the doccommands integration-only markers
  with the doccheck gate (markers pinned, matrix regen re-run), the
  CLI help and error-shape contract (help on stdout exit 0; usage
  errors as exactly one prefixed line), the client residual batches
  (the TS call/onData/onSocketDown guards, the py error-body and
  late-response guards, the walkObject compositional traversal), the
  fsc password environment surface, and the recorder mute note.

<!-- v0.1.0 is cut at the publication flip (the founder's action):
     this section is renamed to [0.1.0] with its date then. -->
