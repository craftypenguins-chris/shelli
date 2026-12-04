package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const maxProfileFile = 256*1024
const maxProfiles = 128

var profileNamePattern=regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$")
var profileTargetPattern=regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}(@[A-Za-z0-9][A-Za-z0-9_.-]{0,127})?$")
var profileIdentityPattern=regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_.@-]{0,253}$")

type ProfilePrivilege struct {
	TTL string `json:"ttl,omitempty"`
	IdleTimeout string `json:"idle_timeout,omitempty"`
}

// ConnectionProfile describes only supported transports and non-secret
// operational defaults. It cannot contain commands, env vars or credentials.
type ConnectionProfile struct {
	Transport string `json:"transport"`
	Target string `json:"target,omitempty"`
	ExpectedHost string `json:"expected_host"`
	ExpectedUser string `json:"expected_user"`
	Guarded *bool `json:"guarded,omitempty"`
	ReadyTimeout int `json:"ready_timeout,omitempty"`
	ExecutionTimeout int `json:"execution_timeout,omitempty"`
	Privilege ProfilePrivilege `json:"privilege,omitempty"`
}

type ProfileDefaults struct {
	Name string `json:"name"`
	Transport string `json:"transport"`
	Target string `json:"target,omitempty"`
	ReadyTimeout int `json:"ready_timeout"`
	ExecutionTimeout int `json:"execution_timeout"`
	PrivilegeTTLSeconds int `json:"privilege_ttl_seconds"`
	PrivilegeIdleSeconds int `json:"privilege_idle_seconds"`
}

type ProfileConfig struct {
	Profiles map[string]ConnectionProfile `json:"profiles"`
}

func ProfilePath(override string) (string,error) {
	if override!="" { return filepath.Abs(override) }
	if path:=os.Getenv("SHELLI_PROFILES_FILE"); path!="" { return filepath.Abs(path) }
	dir,err:=os.UserConfigDir()
	if err!=nil { return "",err }
	return filepath.Join(dir,"shelli","profiles.json"),nil
}

func profileDuration(value string, fallback time.Duration) (int,error) {
	d:=fallback
	if value!="" { var err error; d,err=time.ParseDuration(value); if err!=nil { return 0,fmt.Errorf("invalid privilege duration") } }
	if d<time.Second || d>24*time.Hour || d%time.Second!=0 { return 0,fmt.Errorf("privilege durations must be whole seconds, 1s–24h") }
	return int(d/time.Second),nil
}

// Resolve validates before constructing the only permitted launcher forms.
// Target is a single conservative token, not arbitrary shell syntax.
func (p ConnectionProfile) Resolve(name string) (ProfileDefaults,string,error) {
	fail:=func(msg string)(ProfileDefaults,string,error){ return ProfileDefaults{},"",fmt.Errorf("invalid profile %q: %s",name,msg) }
	if !profileNamePattern.MatchString(name) { return fail("invalid name") }
	if p.Guarded!=nil && !*p.Guarded { return fail("profiles must be guarded") }
	if !profileIdentityPattern.MatchString(p.ExpectedHost) || !profileIdentityPattern.MatchString(p.ExpectedUser) { return fail("explicit valid expected_host and expected_user required") }
	command:="@SHELLI_BASH@"
	switch p.Transport {
	case "local":
		if p.Target!="" { return fail("local transport cannot specify target") }
	case "ssh","teleport":
		if !profileTargetPattern.MatchString(p.Target) { return fail("invalid transport target") }
		if p.Transport=="ssh" {
			command="ssh -o BatchMode=yes -o StrictHostKeyChecking=yes -tt -- "+p.Target+" @SHELLI_BASH@"
		} else {
			command="tsh ssh --no-relogin --request-mode=off -tt "+p.Target+" @SHELLI_BASH@"
		}
	default: return fail("transport must be local, ssh or teleport")
	}
	ready,execution:=p.ReadyTimeout,p.ExecutionTimeout
	if ready==0 { ready=defaultReadyTimeout }
	if execution==0 { execution=300 }
	if ready<1 || ready>maxReadyTimeout || execution<1 || execution>3600 { return fail("ready_timeout must be 1–900 and execution_timeout 1–3600 seconds") }
	ttl,err:=profileDuration(p.Privilege.TTL,defaultPrivilegeTTL)
	if err!=nil { return fail(err.Error()) }
	idle,err:=profileDuration(p.Privilege.IdleTimeout,defaultPrivilegeIdle)
	if err!=nil { return fail(err.Error()) }
	return ProfileDefaults{Name:name,Transport:p.Transport,Target:p.Target,ReadyTimeout:ready,ExecutionTimeout:execution,PrivilegeTTLSeconds:ttl,PrivilegeIdleSeconds:idle},command,nil
}

// Reject repeated JSON object keys before decoding typed values. The Go
// decoder otherwise accepts duplicates and case-folded field aliases.
func checkProfileJSON(d *json.Decoder,depth int) error {
	if depth>12 { return fmt.Errorf("profile configuration nesting too deep") }
	t,err:=d.Token()
	if err!=nil { return err }
	switch t {
	case json.Delim('{'):
		seen:=map[string]bool{}
		for d.More() {
			k,err:=d.Token()
			if err!=nil { return err }
			key,ok:=k.(string)
			if !ok { return fmt.Errorf("invalid JSON key") }
			key=strings.ToLower(key)
			if seen[key] { return fmt.Errorf("duplicate configuration key") }
			seen[key]=true
			if err=checkProfileJSON(d,depth+1); err!=nil { return err }
		}
		_,err=d.Token()
	case json.Delim('['):
		for d.More() { if err=checkProfileJSON(d,depth+1); err!=nil { return err } }
		_,err=d.Token()
	}
	return err
}

func LoadProfiles(path string) (ProfileConfig,error) {
	f,err:=OpenPrivateFile(path,os.O_RDONLY)
	if err!=nil { return ProfileConfig{},err }
	defer f.Close()
	data,err:=io.ReadAll(io.LimitReader(f,maxProfileFile+1))
	if err!=nil { return ProfileConfig{},err }
	if len(data)>maxProfileFile { return ProfileConfig{},fmt.Errorf("profile configuration exceeds 256 KiB") }
	tokens:=json.NewDecoder(bytes.NewReader(data))
	if err=checkProfileJSON(tokens,0); err!=nil { return ProfileConfig{},fmt.Errorf("invalid profile JSON") }
	if _,err=tokens.Token(); err!=io.EOF { return ProfileConfig{},fmt.Errorf("unexpected trailing profile JSON") }
	d:=json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var config ProfileConfig
	// Avoid echoing raw config or unknown field names into diagnostics.
	if err=d.Decode(&config); err!=nil { return ProfileConfig{},fmt.Errorf("invalid profile configuration: check schema and supported fields") }
	if config.Profiles==nil || len(config.Profiles)>maxProfiles { return ProfileConfig{},fmt.Errorf("profiles object required; maximum 128 profiles") }
	for name,p:=range config.Profiles { if _,_,err=p.Resolve(name); err!=nil { return ProfileConfig{},err } }
	return config,nil
}
