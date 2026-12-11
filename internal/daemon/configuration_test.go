package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDaemonConfiguration(t *testing.T) {
	dir:=privateTestDir(t)
	path:=filepath.Join(dir,"daemon.json")
	t.Setenv("SHELLI_DAEMON_CONFIG",path)
	if _,err:=LoadDaemonConfiguration(); err==nil { t.Fatal("explicit missing config accepted") }
	for _,bad:=range []string{
		"null",
		"{} {}",
		"{\"backend\":\"memory\",\"Backend\":\"file\"}",
		"{\"unknown\":true}",
		"{\"backend\":\"invalid\"}",
		"{\"data_dir\":\"relative/path\"}",
		"{\"log_file\":\"relative.log\"}",
		"{\"max_output_bytes\":0}",
		"{\"max_output_bytes\":1073741825}",
		"{\"stopped_ttl\":\"-1h\"}",
		"{\"stopped_ttl\":\"1ms\"}",
		"{\"stopped_ttl\":\"8761h\"}",
		strings.Repeat(" ",maxDaemonConfig+1),
	} {
		if err:=os.WriteFile(path,[]byte(bad),0600); err!=nil { t.Fatal(err) }
		if _,err:=LoadDaemonConfiguration(); err==nil { t.Fatalf("invalid config accepted (length %d)",len(bad)) }
	}
	valid:="{\"backend\":\"memory\",\"max_output_bytes\":4096,\"stopped_ttl\":\"2h\"}"
	if err:=os.WriteFile(path,[]byte(valid),0600); err!=nil { t.Fatal(err) }
	cfg,err:=LoadDaemonConfiguration()
	if err!=nil || !cfg.Present || cfg.Path!=path || cfg.Settings.Backend!="memory" || cfg.Settings.MaxOutputBytes!=4096 || cfg.Settings.StoppedTTLSeconds!=7200 { t.Fatalf("config: %+v %v",cfg,err) }
	if err=os.Chmod(path,0644); err!=nil { t.Fatal(err) }
	if _,err=LoadDaemonConfiguration(); err==nil { t.Fatal("public config accepted") }
	if err=os.Chmod(path,0600); err!=nil { t.Fatal(err) }
	link:=filepath.Join(dir,"alias.json")
	if err=os.Symlink(path,link); err!=nil { t.Fatal(err) }
	t.Setenv("SHELLI_DAEMON_CONFIG",link)
	if _,err=LoadDaemonConfiguration(); err==nil { t.Fatal("symlink accepted") }
}

func TestDaemonDefaultConfigAbsent(t *testing.T) {
	dir:=privateTestDir(t)
	t.Setenv("SHELLI_DAEMON_CONFIG","")
	t.Setenv("XDG_CONFIG_HOME",dir)
	// On macOS UserConfigDir uses HOME rather than XDG_CONFIG_HOME.
	t.Setenv("HOME",dir)
	cfg,err:=LoadDaemonConfiguration()
	if err!=nil || cfg.Present || cfg.Settings.Backend!="file" || cfg.Settings.MaxOutputBytes!=DefaultMaxOutputSize || cfg.Settings.StoppedTTLSeconds!=0 { t.Fatalf("default config: %+v %v",cfg,err) }
}
