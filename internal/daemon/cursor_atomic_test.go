package daemon

import (
	"bytes"
	"sync"
	"testing"
)

func TestAtomicCursorRead(t *testing.T) {
	for _,kind:=range []string{"memory","file"} {
		t.Run(kind,func(t *testing.T){
			var storage OutputStorage
			if kind=="memory" { storage=NewMemoryStorage(1024*1024) } else {
				fs,err:=NewFileStorage(privateTestDir(t)); if err!=nil { t.Fatal(err) }; storage=fs
			}
			if err:=storage.Create("cursor",&SessionMeta{Name:"cursor"}); err!=nil { t.Fatal(err) }
			payload:=bytes.Repeat([]byte("x"),4096)
			if err:=storage.Append("cursor",payload); err!=nil { t.Fatal(err) }
			var wg sync.WaitGroup
			results:=make(chan CursorRead,20)
			for i:=0;i<20;i++ {
				wg.Add(1)
				go func(){ defer wg.Done(); r,err:=storage.ReadNew("cursor","shared"); if err!=nil { t.Error(err); return }; results<-r }()
			}
			wg.Wait(); close(results)
			n:=0
			for r:=range results { n+=len(r.Data); if r.Position!=4096 { t.Errorf("position %d",r.Position) } }
			if n!=4096 { t.Fatalf("same cursor returned %d bytes",n) }
			r,err:=storage.ReadNew("cursor","independent")
			if err!=nil || !bytes.Equal(r.Data,payload) { t.Fatalf("independent cursor: %v",err) }
			if err:=storage.Append("cursor",[]byte("tail")); err!=nil { t.Fatal(err) }
			for _,name:=range []string{"shared","independent"} {
				r,err:=storage.ReadNew("cursor",name)
				if err!=nil || string(r.Data)!="tail" || r.Position!=4100 { t.Fatalf("%s: %+v %v",name,r,err) }
			}
		})
	}
}

func TestMemoryCursorEviction(t *testing.T) {
	s:=NewMemoryStorage(4)
	if err:=s.Create("test",&SessionMeta{Name:"test"}); err!=nil { t.Fatal(err) }
	if err:=s.Append("test",[]byte("abcd")); err!=nil { t.Fatal(err) }
	if r,err:=s.ReadNew("test","fast"); err!=nil || string(r.Data)!="abcd" { t.Fatalf("first: %+v %v",r,err) }
	if err:=s.Append("test",[]byte("ef")); err!=nil { t.Fatal(err) }
	r,err:=s.ReadNew("test","fast")
	if err!=nil || string(r.Data)!="ef" || r.DroppedBytes!=0 { t.Fatalf("fast: %+v %v",r,err) }
	r,err=s.ReadNew("test","late")
	if err!=nil || string(r.Data)!="cdef" || r.DroppedBytes!=2 { t.Fatalf("late: %+v %v",r,err) }
	if err:=s.Append("test",[]byte("ghijkl")); err!=nil { t.Fatal(err) }
	for _,name:=range []string{"fast","late"} {
		r,err=s.ReadNew("test",name)
		if err!=nil || string(r.Data)!="ijkl" || r.DroppedBytes!=2 { t.Fatalf("%s: %+v %v",name,r,err) }
		r,err=s.ReadNew("test",name)
		if err!=nil || len(r.Data)!=0 || r.DroppedBytes!=0 { t.Fatalf("repeat: %+v %v",r,err) }
	}
	if err:=s.Clear("test"); err!=nil { t.Fatal(err) }
	r,err=s.ReadNew("test","late")
	if err!=nil || r.DroppedBytes!=0 || r.Position!=0 { t.Fatalf("clear: %+v %v",r,err) }
}
