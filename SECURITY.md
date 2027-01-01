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
- AI access (`dbpad-mcp`) is off for every connection until you turn it on. Passwords are never sent to the AI client,
  but **query results are**, and through it they reach the AI provider. So do database error messages; a failed
  connection's message names the host, port and user. Statements run one at a time in server-enforced
  read-only mode, and known functions that reach outside the database are refused. That check is a backstop: a function
  your database user may call can still have side effects, so give AI access a user with SELECT rights only.
- Of the saved passwords, `dbpad-mcp`'s code reads only those of connections with AI access on: the read-only user's, or the
  connection's own where you let AI access use the same user (never on production). This limits dbpad, not other programs:
  passwords are saved through macOS's `security` tool, so **any program running as you, including a coding agent with a
  shell, may be able to read them**. Where that matters, save only a read-only login on this computer.
- When you turn on AI access with a new read-only user, dbpad asks the server what that user may change, on Postgres in up to 50 databases it can open, and warns you if it can write or the check is incomplete. It does
  not see functions that write, nor rights given later. On Redis it sends seven write
  commands with an invalid argument, which Redis refuses before changing anything; it cannot see a user that may only run
  other commands, such as `DEL`. S3 keys are not checked.
- On S3, AI tools can only read, and only inside the connection's own bucket and folder, even when the login reaches more.
  On Redis they can list keys and read values; they cannot send commands, because `CONFIG GET` would show passwords.
- AI tools can search the query history of connections with AI access on, including statements you ran yourself. dbpad
  leaves out statements that look like they contain a password or key; a secret in an unusual place can still get through.
- The chat sends your questions, table structures and query results to the provider of the chosen model
  (Anthropic or OpenAI) with your own API key, which is kept in the Keychain. Continuing a chat with another provider
  sends it the whole chat. Claude Opus 5.6 requires 30-day data retention at Anthropic. OpenAI is asked not to store
  chats (`store: false`) but keeps abuse-monitoring logs for up to 30 days. Chats, including the query
  results the model received, are saved unencrypted in the local SQLite store until you delete them; deleting overwrites
  them in that file. The statements stay in the query history. Answers are shown without loading images or links, because text planted in a
  database could otherwise use them to send data out.
- With Claude Code as the chat's provider, dbpad starts the `claude` program you installed; its login stays with it and is never read by
  dbpad. It runs without built-in tools, your settings, hooks or other MCP servers, and dbpad ends the run if it reports any tool that is not dbpad's own.
- Query history, saved consoles and cached table names are stored **unencrypted** in
  `~/Library/Application Support/dbpad/`. A secret typed into a statement ends up there.
- Read-only connections are a guard against accidents, not a security boundary. For production, use a database user
  that only has the rights it needs.
- TLS is a per-connection setting. With it off, ClickHouse and Redis traffic is not encrypted, and Postgres uses TLS only
  if the server offers it. With it on, ClickHouse and Redis certificates are verified, but **Postgres certificates are
  not** (`sslmode=require`): traffic is encrypted, but an attacker who can intercept it could pose as the server.

Useful reports include: leaked credentials, a write getting through a read-only connection, SQL or command injection
through data or object names, a statement that gets past the limits of AI access, and content from a database running as code in the UI.
