# Security policy

dbpad holds database credentials and runs statements on production databases, so security reports are welcome.

## Reporting a vulnerability

Please **do not open a public issue**. Report it privately on GitHub: the repository's **Security** tab →
**Report a vulnerability**
([direct link](https://github.com/HMVarshney/dbpad/security/advisories/new)), or email
[varshney.hm@gmail.com](mailto:varshney.hm@gmail.com) with "dbpad security" in the subject.

Include the dbpad version, the macOS version, the database kind and version, and the steps to reproduce it. Remove
passwords, host names and real data from logs and screenshots, including `dbpad.log`.

dbpad is maintained in spare time: there is no guaranteed response time and no bug bounty. Please allow a fix to be
released before publishing details.

## Supported versions

Only the latest version gets security fixes.

## What dbpad does and does not protect

- Passwords are stored in the macOS Keychain, never in dbpad's files, logs or history. Dump import and export pass the
  password to `psql`, `pg_restore` and `pg_dump` in the `PGPASSWORD` environment variable.
- The UI calls the Go code inside the app's process. dbpad opens no network port.
- Query history, saved consoles and cached table names are stored **unencrypted** in
  `~/Library/Application Support/dbpad/`. A secret typed into a statement ends up there.
- Read-only connections are a guard against accidents, not a security boundary. For production, use a database user
  that only has the rights it needs.
- TLS is a per-connection setting. With it off, ClickHouse and Redis traffic is not encrypted, and Postgres uses TLS only
  if the server offers it. With it on, ClickHouse and Redis certificates are verified, but **Postgres certificates are
  not** (`sslmode=require`): traffic is encrypted, but an attacker who can intercept it could pose as the server.

Useful reports include: leaked credentials, a write getting through a read-only connection, SQL or command injection
through data or object names, and content from a database running as code in the UI.
