# Security Policy

English | [简体中文](SECURITY.zh-CN.md)

## Supported versions

Only the latest release (currently `0.3.x`) receives security fixes.

## Reporting a vulnerability

Please **do not** open a public issue. Report it through GitHub [Private vulnerability reporting](https://github.com/kenote/opsbox/security/advisories/new) with:

- Affected version and reproduction steps
- Impact scope (local privilege escalation, SSH credential leakage, command injection, site bypass, etc.)
- A suggested fix if you have one

## Security model

- Listens only on `127.0.0.1` and authenticates with a random token generated at startup
- Host passwords and secret app parameters are encrypted at rest with AES-256-GCM (the `secret.key` file is 0600)
- Private keys are referenced read-only; they are never copied or uploaded
- SSH host keys are recorded on first connect (TOFU); a changed fingerprint is rejected
- All remote commands are argument-checked and single-quote escaped, and file paths are protected against traversal
