# Security Policy

## Secrets

Do not commit real tokens, API keys, TLS private keys, SQLite databases, logs,
PID files, or built binaries. Runtime and build artifacts are ignored by
`.gitignore`.

Generate local secrets with:

```bash
openssl rand -hex 32
```

Use `API_KEY` for dashboard-to-server internal API authentication in any
deployment where the dashboard or management endpoint can be reached by other
hosts.

## Reporting Vulnerabilities

Please report suspected vulnerabilities privately to the maintainers before
opening a public issue. Include affected versions, reproduction steps, and any
known mitigations.
