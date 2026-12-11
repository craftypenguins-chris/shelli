---
status: accepted
---

# Large files use a separate bulk channel

An armored transfer keeps the guarded session's execution context, including sudo or a container, and stays the path for small verified files at the 1 MiB ceiling. A large file, such as an ISO, moves on a separate bulk channel as the normal login and does not enter sudo or a container. The alternative was to raise the armored ceiling or to carry the large file through the guarded session with a remote helper or SFTP.
