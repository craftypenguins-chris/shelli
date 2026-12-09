package daemon

import (
	"fmt"
	"time"
)

// One bounded, in-memory metadata record per session. Status contains no
// payload, command, context token or remote output. The internal active
// record holds the context token only until completion. Server.mu protects it.
type StreamStatus struct {
	OperationID string `json:"operation_id"`
	Session string `json:"session"`
	InstanceID string `json:"instance_id"`
	ContextGeneration int `json:"context_generation"`
	Operation string `json:"operation"`
	State string `json:"state"`
	TotalBytes int `json:"total_bytes"`
	AcknowledgedBytes int `json:"acknowledged_bytes"`
	AcknowledgedPackets int `json:"acknowledged_packets"`
	CancelRequested bool `json:"cancel_requested"`
	TerminalRestored bool `json:"terminal_restored"`
	LauncherStopRequested bool `json:"launcher_stop_requested"`
	LauncherCleanupPending bool `json:"launcher_cleanup_pending"`
	StartedAt time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

type streamRecord struct {
	status StreamStatus
	token string
	deadline time.Time
}

func streamStatusSnapshot(h *sessionHandle) StreamStatus {
	st:=h.streamRecord.status
	st.LauncherCleanupPending=h.cmd!=nil && (st.LauncherStopRequested || (st.State=="uncertain" && (h.state==StateStopped || h.transportLost)))
	return st
}

func (s *Server) handleStreamControl(req Request) Response {
	s.mu.Lock()
	defer s.mu.Unlock()
	h:=s.handles[req.Name]
	if h==nil || h.streamRecord==nil { return Response{Error:"NOT_FOUND: no stream operation for session"} }
	r:=h.streamRecord
	if req.Action=="machine-stream-status" {
		if req.StreamOperationID!="" && req.StreamOperationID!=r.status.OperationID { return Response{Error:"NOT_FOUND: stream operation replaced"} }
		return Response{Success:true,Data:streamStatusSnapshot(h)}
	}
	if req.StreamOperationID!=r.status.OperationID || req.ExpectedInstance!=r.status.InstanceID ||
		req.ExpectedGeneration!=r.status.ContextGeneration || h.managed==nil ||
		h.managed.instance!=r.status.InstanceID || h.managed.generation!=r.status.ContextGeneration || h.managed.token!=r.token {
		return Response{Error:"CONTEXT_MISMATCH: stream operation or context changed"}
	}
	if s.stopping || h.state!=StateRunning || h.transportLost || h.pty==nil || !h.agentBusy || !h.privateMode || h.agentPoisoned ||
		childEnded(h.managed) || !time.Now().Before(r.deadline) ||
		(r.status.State!="starting" && r.status.State!="transferring") {
		return Response{Error:"NOT_ACTIVE: stream is closing, finished or unavailable"}
	}
	// No terminal bytes from this RPC. The owning lease decides the next
	// boundary under the same lock. Cancellation is a safety action, so
	// audit failure cannot prevent it.
	if !r.status.CancelRequested {
		r.status.CancelRequested=true
		s.auditLocked(h,"stream_cancel","requested")
	}
	return Response{Success:true,Data:streamStatusSnapshot(h)}
}

func (c *Client) StreamStatus(name,id string)(StreamStatus,error) {
	if id!="" && !taskIDPattern.MatchString(id) { return StreamStatus{},fmt.Errorf("INVALID_REQUEST: invalid operation ID") }
	r,e:=decodeTask[StreamStatus](c.send(Request{Action:"machine-stream-status",Name:name,StreamOperationID:id}))
	if e!=nil { return StreamStatus{},e }
	if r.Session!=name || !taskIDPattern.MatchString(r.OperationID) || !taskIDPattern.MatchString(r.InstanceID) ||
		r.ContextGeneration<1 || (id!="" && id!=r.OperationID) || r.TotalBytes<0 || r.TotalBytes>MaxStreamProbe ||
		r.AcknowledgedBytes<0 || r.AcknowledgedBytes>r.TotalBytes || r.AcknowledgedPackets!=(r.AcknowledgedBytes+streamChunk-1)/streamChunk {
		return StreamStatus{},fmt.Errorf("INTEGRITY: invalid stream status")
	}
	return r,nil
}

func (c *Client) CancelStream(name,id,instance string,generation int)(StreamStatus,error) {
	if !taskIDPattern.MatchString(id) || instance=="" || !validMachinePin(instance,generation) { return StreamStatus{},fmt.Errorf("INVALID_REQUEST: exact operation and context pins required") }
	r,e:=decodeTask[StreamStatus](c.send(Request{Action:"machine-stream-cancel",Name:name,StreamOperationID:id,ExpectedInstance:instance,ExpectedGeneration:generation}))
	if e!=nil { return StreamStatus{},e }
	if r.Session!=name || r.OperationID!=id || r.InstanceID!=instance || r.ContextGeneration!=generation || !r.CancelRequested { return StreamStatus{},fmt.Errorf("INTEGRITY: invalid cancellation admission") }
	return r,nil
}
