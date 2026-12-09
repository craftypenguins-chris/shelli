---
status: accepted
---

# The audit log omits secrets

The security audit records privilege transitions and policy denials, and it leaves out command text, context tokens, authentication responses, and command output. The alternative was a forensic log of what ran, which would also store secrets in a local file.
