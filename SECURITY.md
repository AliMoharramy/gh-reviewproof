# Security policy

## Supported versions

ReviewProof is in alpha development. There is no generally available or security-supported release yet. The source on main is the current development line, not a production security guarantee.

## Reporting a vulnerability

Sign in to GitHub and [report a vulnerability privately](https://github.com/AliMoharramy/gh-reviewproof/security/advisories/new). Include the affected revision, impact, a minimal reproduction with synthetic data, and any suggested mitigation. Omit credentials, private repository information and sensitive logs.

If you cannot access the form, use [GitHub Issues](https://github.com/AliMoharramy/gh-reviewproof/issues) only to request a private contact method. Keep the vulnerability and reproduction details out of public issues and pull requests.

ReviewProof has no published response deadline or coordinated disclosure schedule.

## Security model

ReviewProof is read-only for inspected public GitHub.com pull requests. It uses existing non-refreshing gh authentication, bounded requests and evidence, final public-visibility checks, conservative report validation, and sanitized human output. These design controls do not establish full security acceptance. See the [threat model](docs/THREAT-MODEL.md) and [current status](docs/STATUS.md).
