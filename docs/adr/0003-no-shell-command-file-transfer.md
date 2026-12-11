---
status: accepted
---

# File bytes do not travel as one shell command

A remote file moves in frames that stay under Shelli's line limit, which sits below the Linux canonical terminal limit so a line cannot be truncated before the shell sees it. Inline transfer stays the default, and a failed armored transfer does not fall back to the other path. The alternative was to raise the line size or to retry the file through the shell after the armored helper failed.
