---
status: accepted
---

# Uncertain context is quarantine

When Shelli cannot prove which execution context a guarded session is in, the session is quarantined and will not run another command. Expiry of a sudo or container context does not fall through to the parent, and recovery cannot bypass an ambiguous timeout or an identity mismatch. The alternative was to retry or resume on the parent shell, which can run a command as the wrong user.
