# Shelli

The language for a local agent operating a remote Linux shell and its files through one persistent session, without treating that session as a new login each time.

## Language

### Sessions

**Guarded session**:
A persistent remote shell whose identity Shelli has verified and will keep enforcing.
_Avoid_: Managed session, connection, SSH session

**Execution context**:
The remote identity a command runs as: which host, which user, and whether that user is inside another shell such as a container.
_Avoid_: Environment, working directory, prompt

**Context stack**:
The nested execution contexts of one guarded session, from the original shell out to the current one.
_Avoid_: Session list, history

**Connection profile**:
Saved instructions for opening a guarded session, with no credentials in the profile.
_Avoid_: Host alias, SSH config

### Files

**Write grant**:
A short-lived allowance for one execution context to change remote files. It does not follow the session into another context.
_Avoid_: Sudo, write mode, permission
