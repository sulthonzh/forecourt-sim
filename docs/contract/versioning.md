# Versioning policy

The one page that says how forecourt-sim versions things: the product,
the wire contract, and the clients. It exists so nobody has to reverse
the version model out of build flags and docs.

## The product version

One stamped product semver. The git tag is the product version: the
release workflow stamps the tag into the single variable
internal/version.Value at link time (ldflags -X), an unstamped build
reports "dev", GET /healthz answers {"ok":true,"version":<value>},
and forecourt-sim --version prints it. There is no other version
surface: no per-binary version files, no separate client version
schemes. v0.1.0 is cut at the publication flip, not before.

## The wire contract version

The wire envelope field v stays 1. It is frozen: v=1 is the only
contract version, and a future v2 means a NEW contracts/v2/ directory
with the envelope v const at 2, never an edit to the v1 files. The
contracts/vN directory is the schema namespace (directory-as-namespace
with prefixed loader keys, the schema-design freeze decision). A v1
client keeps working against a v1 station whatever the product tag
says. A station rejects a frame carrying a wire v it does not know
with the unsupported_version error (today: any v other than 1). A
future v2 station rejects v1 traffic with the same
unsupported_version error unless it explicitly declares a dual-accept
transition window.

## Breaking changes in v1

The contract is additive-only within v1:

- A new optional field on a request payload is additive and safe:
  stations that predate the field ignore what they do not know.
- A new field on a station-emitted object (responses, events, the
  station document) is additive only while the contract tells
  consumers to tolerate unknown fields in station output. The
  recorder's canonical-JSON replay equality is the compatibility
  oracle: an emitted-field change must keep transcripts replaying
  equal across the change, or it is a breaking change and needs v2.

Nothing else changes inside v1: no field renames, no type changes, no
semantic changes to existing fields. The changelog records every
contract-surface change (the internal/style guard fails a commit or
pull request that touches contracts/** or docs/contract/** without a
CHANGELOG.md change).

## The clients

Both client packages (clients/python, clients/typescript) follow the
product unit: their package version fields carry the product version
and move only with the product tag, never on their own schedule.

## The control plane and the data plane

The control plane (HTTP, QA-only) reports the product version via
/healthz and follows the product's compatibility rules. The data plane
(the device and controller wires) carries the contract version v, and
its compatibility is the wire contract's, not the product tag's. The
path versioning strategy (/control/v1/... style) stays declined for
the control plane, as a promise: versioning travels in the body field
v on the data plane and in the product tag on the control plane.

## Maintained signal

Until the public flip there is no badge (the repository is private):
the maintained signal is the release train itself, the changelog, the
tagged draft releases, and SECURITY.md. The private vulnerability
reporting channel is public-repository-only (its API returns 404
while the repository is private), so the flip procedure enables it
on the day the repository becomes public; the fourth flip gate in
AGENTS.md carries the exact steps.
