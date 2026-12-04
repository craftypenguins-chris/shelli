package cmd

import (
	"fmt"
	"sort"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

var profilesFile string
var profileListJSON,profileShowJSON bool
var profileCmd=&cobra.Command{Use:"profile",Short:"Inspect reusable guarded connection profiles"}

func readProfiles() (daemon.ProfileConfig,error) {
	path,err:=daemon.ProfilePath(profilesFile)
	if err!=nil { return daemon.ProfileConfig{},err }
	return daemon.LoadProfiles(path)
}

type profileView struct {
	daemon.ProfileDefaults
	ExpectedHost string `json:"expected_host"`
	ExpectedUser string `json:"expected_user"`
	Guarded bool `json:"guarded"`
}

func viewProfile(name string,p daemon.ConnectionProfile) (profileView,error) {
	d,_,err:=p.Resolve(name)
	return profileView{ProfileDefaults:d,ExpectedHost:p.ExpectedHost,ExpectedUser:p.ExpectedUser,Guarded:true},err
}

var profileListCmd=&cobra.Command{
	Use:"list",Args:cobra.NoArgs,Short:"List validated profiles without connecting",
	RunE:func(cmd *cobra.Command,args []string)error{
		config,err:=readProfiles()
		if err!=nil { return err }
		names:=make([]string,0,len(config.Profiles))
		for name:=range config.Profiles { names=append(names,name) }
		sort.Strings(names)
		views:=make([]profileView,0,len(names))
		for _,name:=range names {
			v,err:=viewProfile(name,config.Profiles[name])
			if err!=nil { return err }
			views=append(views,v)
		}
		if profileListJSON { return printTaskJSON(views) }
		for _,v:=range views { fmt.Printf("%s\t%s\t%s@%s\n",v.Name,v.Transport,v.ExpectedUser,v.ExpectedHost) }
		return nil
	},
}

var profileShowCmd=&cobra.Command{
	Use:"show NAME",Args:cobra.ExactArgs(1),Short:"Show resolved profile defaults without connecting",
	RunE:func(cmd *cobra.Command,args []string)error{
		config,err:=readProfiles()
		if err!=nil { return err }
		p,ok:=config.Profiles[args[0]]
		if !ok { return fmt.Errorf("profile not found") }
		v,err:=viewProfile(args[0],p)
		if err!=nil { return err }
		if profileShowJSON { return printTaskJSON(v) }
		fmt.Printf("Profile: %s\nTransport: %s\nTarget: %s\nExpected identity: %s@%s\nReady timeout: %ds\nExecution timeout: %ds\nPrivilege TTL: %ds\nPrivilege idle: %ds\n",v.Name,v.Transport,v.Target,v.ExpectedUser,v.ExpectedHost,v.ReadyTimeout,v.ExecutionTimeout,v.PrivilegeTTLSeconds,v.PrivilegeIdleSeconds)
		return nil
	},
}

func init(){
	rootCmd.PersistentFlags().StringVar(&profilesFile,"profiles-file","","Override private profiles.json path")
	rootCmd.AddCommand(profileCmd)
	profileCmd.AddCommand(profileListCmd,profileShowCmd)
	profileListCmd.Flags().BoolVar(&profileListJSON,"json",false,"Output JSON")
	profileShowCmd.Flags().BoolVar(&profileShowJSON,"json",false,"Output JSON")
}
