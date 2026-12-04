package cmd

import (
	"bytes"
	"testing"
)

func TestSafeStreamEverySplit(t *testing.T) {
	raw:=[]byte("hello \u00e9\u4e2d\U0001f642\n\x1b]52;c;secret\x07\x1b[6n\x1bPpayload\x1b\\\x9b\x00\r\u202e")
	want:=safeTaskText(raw)
	if want!="hello \u00e9\u4e2d\U0001f642\n\\x1b]52;c;secret\\x07\\x1b[6n\\x1bPpayload\\x1b\\\\x9b\\x00\\x0d\\u{202e}" {
		t.Fatalf("safe output: %q",want)
	}
	for i:=0;i<=len(raw);i++ {
		var f safeStream
		var got bytes.Buffer
		got.Write(f.render(raw[:i],false))
		got.Write(f.render(raw[i:],false))
		got.Write(f.render(nil,true))
		if got.String()!=want { t.Fatalf("split %d: %q",i,got.String()) }
	}
	var f safeStream
	var got bytes.Buffer
	for _,b:=range raw { got.Write(f.render([]byte{b},false)) }
	got.Write(f.render(nil,true))
	if got.String()!=want { t.Fatalf("byte splits: %q",got.String()) }
}

func TestSafeStreamGapAndEOF(t *testing.T) {
	var f safeStream
	if got:=f.render([]byte{0xe2,0x82},false); len(got)!=0 { t.Fatalf("premature partial rune: %q",got) }
	if got:=f.render(nil,true); string(got)!="\\xe2\\x82" { t.Fatalf("gap flush: %q",got) }
	if got:=f.render([]byte{0xac},true); string(got)!="\\xac" { t.Fatalf("gap joined bytes: %q",got) }
}
