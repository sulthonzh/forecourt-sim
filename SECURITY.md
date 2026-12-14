# Security policy

## Reporting a vulnerability

Report vulnerabilities through GitHub's private vulnerability
reporting: open this repository's Security tab and choose "Report a
vulnerability". Reports stay private. Do not open a public issue for a
security report.

- Acknowledgement within 72 hours of a report.
- A fix or a mitigation targeted within 14 to 30 days of acceptance,
  with progress on the advisory.
- Credit: reporters are credited in the advisory by default; say
  otherwise in your report and the credit is dropped.
- Supported versions: v0.1.0 (unreleased). Fixes land on the latest
  release only.

## Threat model

The model lives where the surfaces are specified; this section links
rather than forks it.

- What the project is and is not (integration software developed
  without hardware; the simulator is a test double, not a security
  boundary): README.md, the opening paragraphs and "Start here".
- The control plane is unauthenticated by design and QA-only: every
  default bind is the loopback interface, it must never be exposed
  beyond the host, and its rate limit is an abuse bound, not access
  control: docs/contract/control.md, the opening paragraphs.
- Device interfaces and the control plane are separate listeners with
  no route between them: a device port never answers a control
  operation (docs/contract/control.md; asserted by tests).
- The compose front door publishes ports on the engine host's
  loopback only (compose.yaml).
- Secrets never live in the repository; CI scans the full history for
  them on every push and pull request.
