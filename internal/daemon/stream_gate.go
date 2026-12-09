package daemon

import (
	"fmt"
	"crypto/sha256"
)

// The foreground subshell stays in control of the terminal after a failed
// helper exit, including a worker SIGKILL. A parent interactive shell must
// not read pending armored input. The nonce-bound failure indication is
// deliberately not a valid protocol response. Never return a prompt on
// this path; the daemon must quarantine and destroy the session.
// This cannot contain SIGKILL of the gate itself or arbitrary relay death.
func streamFailureGate(worker,id string) string {
	return "( if "+worker+"; then :; else "+
		"trap ':' INT QUIT TSTP TERM; "+
		"command stty raw -echo 2>/dev/null || :; "+
		"builtin printf '%s' "+bashQuote("SLF2"+id)+"; "+
		"while :; do IFS= builtin read -r -N 4096 -t 1 _shelli_discard || :; "+
		"command sleep 1 || :; done; fi )"
}

// Fixed protocol operations, not arbitrary client-provided commands.
const streamEchoMode = "echo"
const streamHashMode = "hash"

type streamPlan struct {
	mode string
	cancelAfter int // -1 means complete; otherwise number of chunks to accept
}

func (p streamPlan) validate(n int) error {
	if p.mode!=streamEchoMode && p.mode!=streamHashMode { return fmt.Errorf("INVALID_REQUEST: stream operation must be echo or hash") }
	chunks:=(n+streamChunk-1)/streamChunk
	if p.cancelAfter < -1 || p.cancelAfter>chunks { return fmt.Errorf("INVALID_REQUEST: cancel-after must be a valid packet boundary") }
	return nil
}

func (p streamPlan) accepted(data []byte) []byte {
	if p.cancelAfter<0 { return data }
	return data[:min(len(data),p.cancelAfter*streamChunk)]
}

func (p streamPlan) response(chunk []byte)(byte,[]byte) {
	if p.mode==streamHashMode {
		d:=sha256.Sum256(chunk)
		return 'H',d[:]
	}
	return 'D',chunk
}

func (p streamPlan) closeKinds()(byte,byte) {
	if p.cancelAfter>=0 { return 'C','K' }
	return 'Q','A'
}
