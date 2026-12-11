---
status: accepted
---

# The daemon supplies the readiness prompt

A guarded session is ready only after the daemon sees the prompt it supplied, using the `@SHELLI_BASH@` placeholder in the launch command. Shelli does not treat the remote shell's own prompt as ready, because that prompt may still be an authentication prompt. The alternative was to detect whatever prompt the remote shell already uses.
