package daemon

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestPrivateDispatchShortWrites(t *testing.T) {
	wire:=[]byte(strings.Repeat("0123456789",349)+"\n")
	var received []byte
	calls:=0
	err:=sendPrivateLine(wire,func(p []byte)(int,error){
		calls++
		if len(p)>512 { t.Fatal("unbounded syscall") }
		// Simulate backpressure between partial successful writes.
		if calls%4==1 { return 0,nil }
		n:=min(len(p),173)
		received=append(received,p[:n]...)
		return n,nil
	})
	if err!=nil || !bytes.Equal(received,wire) { t.Fatalf("dispatch mismatch: %v",err) }
}

func TestPrivateDispatchStopsOnUncertainFailure(t *testing.T) {
	wire:=[]byte(strings.Repeat("x",1500)+"\n")
	var received []byte
	calls:=0
	err:=sendPrivateLine(wire,func(p []byte)(int,error){
		calls++
		if calls==1 {
			received=append(received,p[:137]...)
			return 137,nil
		}
		if calls==2 {
			received=append(received,p[:23]...)
			return 23,errors.New("fixture transport failure")
		}
		t.Fatal("dispatch retried after fatal failure")
		return 0,nil
	})
	if err==nil || !strings.Contains(err.Error(),"after 160 of 1501 bytes") || !bytes.Equal(received,wire[:160]) || calls!=2 { t.Fatalf("unexpected failure handling: %v",err) }
}

func TestPrivateDispatchStopsOnDeadlineDuringBackpressure(t *testing.T) {
	calls:=0
	err:=sendPrivateLine([]byte("fixture\n"),func(p []byte)(int,error){
		calls++
		if calls==1 { return 0,nil }
		return 0,errors.New("transition deadline exceeded")
	})
	if err==nil || calls!=2 || !strings.Contains(err.Error(),"after 0 of 8 bytes") { t.Fatalf("deadline handling: %v",err) }
}
