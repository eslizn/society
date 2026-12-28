# Security Policy

## Supported Versions

| Version | Supported |
|---|---|
| `0.1.x` | Yes |
| `< 0.1.0` | No |

## Reporting a Vulnerability

Please **do not** report security vulnerabilities through public GitHub issues.

Submit reports privately using GitHub Security Advisories:

- https://github.com/eslizn/society/security/advisories/new

Include as much detail as possible:

- Affected module(s) and version/commit SHA.
- Steps to reproduce or a minimal proof of concept.
- Potential impact (for example credential exposure, guardrail bypass, or SSRF).

We aim to acknowledge reports within **3 business days** and provide an initial remediation assessment within **7 business days**. Coordinated disclosure timelines will be agreed upon with the reporter.

## Security Design Principles

- **Zero environment-variable reads**: Non-test Go code never calls `os.Getenv` or `os.LookupEnv`. Credentials, keys, clocks, and storage backends are injected explicitly.
- **Encrypted credentials at rest**: `core/security.SecretBox` encrypts sensitive account config fields using AES-256-GCM with HKDF-SHA256 context-derived keys and masks secrets as `***` on read.
- **Signed temporary media URLs**: `core/security.MediaSigner` issues and constant-time verifies expiry- and digest-bound HMAC-SHA256 URL tokens.
- **Payment confirmation guardrail**: `PaymentPort.HandlePayment` requires explicit `Confirm: true` and is gated by `WriteEnabled`, `Cooldown`, and 24-hour idempotency checks.
- **No anti-bot or access-control bypasses**: Society never solves or bypasses CAPTCHAs, WAF challenges, or platform authentication gates; risk-control responses are returned explicitly as `core/domain` sentinel errors with remediation guidance.
