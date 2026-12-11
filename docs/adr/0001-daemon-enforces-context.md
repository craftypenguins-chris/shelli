---
status: accepted
---

# The daemon enforces execution context

A guarded session's context token lives in the daemon. Later commands are checked against that stored token, so a caller cannot drop the check by omitting it. The alternative was for Cursor to remember the token and pass it on every command, which fails closed only when the caller cooperates.
