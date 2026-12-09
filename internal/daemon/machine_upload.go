package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

const MaxUploadChunk = 768
const MaxUploadProbe = 4096

// Each round is constructed locally by the daemon; the peer cannot supply
// shell producers. The first round ID also identifies the entire operation.
type machineRound struct {
	id,producer string
	expected []byte
	verifyUpload bool
}

func uploadRounds(data []byte) ([]machineRound,error) {
	if len(data)>MaxUploadProbe { return nil,fmt.Errorf("INVALID_REQUEST: upload probe exceeds 4096 bytes") }
	rounds:=make([]machineRound,0,max(1,(len(data)+MaxUploadChunk-1)/MaxUploadChunk))
	for offset:=0; offset<len(data) || len(rounds)==0; {
		end:=min(len(data),offset+MaxUploadChunk)
		part:=data[offset:end]
		id,err:=newFrameID()
		if err!=nil { return nil,err }
		encoded:=base64.StdEncoding.EncodeToString(part)
		rounds=append(rounds,machineRound{id:id,producer:"builtin printf '%s' "+bashQuote(encoded)+" | command base64 -d",expected:part,verifyUpload:true})
		offset=end
	}
	return rounds,nil
}

func (s *Server) handleUploadProbe(req Request) Response {
	if req.FS!=nil || req.TimeoutSec<1 || req.TimeoutSec>30 || len(req.Upload)>MaxUploadProbe {
		return Response{Error:"INVALID_REQUEST: upload probe requires at most 4096 bytes and timeout 1–30 seconds"}
	}
	if !validMachinePin(req.ExpectedInstance,req.ExpectedGeneration) { return Response{Error:"INVALID_CONTEXT: instance and generation must be pinned together"} }
	rounds,err:=uploadRounds(req.Upload)
	if err!=nil { return Response{Error:"upload probe preparation failed"} }
	return s.runMachineRounds(req,rounds)
}

func validMachinePin(instance string,generation int) bool {
	return (instance=="" && generation==0) || (generation>0 && taskIDPattern.MatchString(instance))
}

// Diagnostic only: upload arbitrary bounded binary data to a remote
// decoder and verify it returns byte-for-byte. No remote file is created.
func (c *Client) UploadProbe(name string,data []byte,timeout int,guard ShellGuard,instance string,generation int) (MachineResult,error) {
	if len(data)>MaxUploadProbe || timeout<1 || timeout>30 || !validMachinePin(instance,generation) { return MachineResult{},fmt.Errorf("INVALID_REQUEST: upload probe limit, timeout or pin") }
	r,err:=decodeTask[MachineResult](c.send(Request{Action:"machine-upload-probe",Name:name,Upload:data,TimeoutSec:timeout,ExpectHost:guard.Host,ExpectUser:guard.User,ExpectContext:guard.Context,ExpectedInstance:instance,ExpectedGeneration:generation}))
	if err!=nil { return MachineResult{},err }
	digest:=sha256.Sum256(data)
	if !bytes.Equal(r.Data,data) || r.Size!=len(data) || r.SHA256!=hex.EncodeToString(digest[:]) || !taskIDPattern.MatchString(r.OperationID) || !taskIDPattern.MatchString(r.InstanceID) || r.ContextGeneration<1 { return MachineResult{},fmt.Errorf("INTEGRITY: upload round trip mismatch") }
	if instance!="" && (r.InstanceID!=instance || r.ContextGeneration!=generation) { return MachineResult{},fmt.Errorf("CONTEXT_MISMATCH") }
	return r,nil
}
