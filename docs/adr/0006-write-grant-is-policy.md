---
status: accepted
---

# A write grant is policy, not authorization

A write grant is the daemon's short-lived allowance for one execution context to change remote files. The remote user's permissions still decide whether the write succeeds, and entering another context clears the grant. The alternative was to treat the grant as operating-system authorization.
