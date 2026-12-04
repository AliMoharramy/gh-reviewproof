# Security policy

## Supported versions

ReviewProof is in alpha development. There is no generally available or security-supported release yet. The source on main is the current development line, not a production security guarantee.

## Reporting a vulnerability

Please do not report exploitable vulnerabilities, credentials, private repository information, or sensitive reproduction data in public issues or pull requests.

Use GitHub's [private vulnerability reporting page](https://github.com/AliMoharramy/gh-reviewproof/security/advisories/new) if the repository provides that feature. Availability has not yet been confirmed. A dedicated security contact and support email are pending maintainer confirmation; if private reporting is unavailable, do not disclose the vulnerability publicly while requesting a private contact route from the maintainer.

A useful private report includes the affected revision, impact, a minimal safe reproduction, and suggested mitigation. Never include a real credential. No response-time or coordinated-disclosure commitment is implied until a maintainer policy is confirmed.

## Security model

ReviewProof is read-only for inspected public GitHub.com pull requests. It uses existing non-refreshing gh authentication, bounded requests and evidence, final public-visibility checks, conservative report validation, and sanitized human output. These design controls do not establish full security acceptance. See the [threat model](docs/THREAT-MODEL.md) and [current status](docs/STATUS.md).
