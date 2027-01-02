// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"errors"
	"testing"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// covers: LUA-COMPAT-001
func TestLuaDateAndDifference(t *testing.T) {
	r := runScriptT(t, `
 assert(os.date("!%a", 0)=="Thu")
 assert(os.date("!%%a *%a* %a%a %%%a", 86400)=="%a *Fri* FriFri %Fri")
 assert(os.date("!*t",0).wday==5)
 assert(os.difftime(10.2,3.8)==7 and os.difftime(1.7,-1.7)==2)
 assert(os.difftime(23)==23 and os.difftime(2,nil)==2)
 assert(not pcall(os.difftime,1,false))
 local x=false; local function f()return true end
 x=f() and 1 and x; assert(x==false)
 x=(x or f()) and x; assert(x==false)
 `, ScriptOptions{})
	if r.res.Err != nil {
		t.Fatalf("%v: %s", r.res.Err, r.stderr)
	}
}

// covers: LUA-COMPAT-001
func TestDynamicCalls(t *testing.T) {
	missing := proto.Errorf("method_not_found", "unknown method")
	f := &fakeCaller{answers: map[string]string{
		"session.next_generation": `{"ok":true}`, "client.on_future": `{"ok":true}`,
		"help.all": `{"methods":[
  {"name":"session.view","input_schema":{"properties":{"session_id":{}}}},
  {"name":"session.create","input_schema":{"properties":{}}},
  {"name":"session.new_split","input_schema":{"properties":{"session_id":{}}}},
  {"name":"client.inspect","input_schema":{"properties":{"client_id":{}}}}
  ]}`,
	}, errs: map[string]error{
		"session.veiw":       missing,
		"client.inspec":      missing,
		"session.creat":      missing,
		"session.new_splitt": missing,
		"session.bad":        errors.New("cannot reach host"),
	}}
	opts := ScriptOptions{Caller: f, SessionID: "session:foo"}
	r := runScriptT(t, `
 assert(rex.session.next_generation().ok)
 assert(rex.client.on_future{client_id="client:foo"}.ok)
 local a,b=rex.client.inspect{}; assert(a==nil and b:find("pass client_id"))
 local function check(fn,arg,msg)
  local ok,err=pcall(fn,arg); assert(not ok and err:sub(-#msg)==msg, tostring(err))
 end
 check(rex.session.veiw, {}, "session.veiw: no such method. Did you mean view?")
 check(rex.session.new_splitt, {}, "session.new_splitt: no such method. Did you mean new_split?")
 check(rex.client.inspec, {client_id="client:x"}, "client.inspec: no such method. Did you mean inspect?")
 check(rex.session.creat, {}, "session.creat: no such method")
 local v,e=rex.session.bad(); assert(v==nil and e=="cannot reach host")
 v,e=rex.call("session.veiw",{}); assert(v==nil and e:find("method_not_found"))
 `, opts)
	if r.res.Err != nil {
		t.Fatalf("%v: %s", r.res.Err, r.stderr)
	}
	f.errs["help.all"] = errors.New("help not available")
	r = runScriptT(t, `local ok,e=pcall(rex.session.veiw); assert(not ok and e:find("no such method"))`, opts)
	if r.res.Err != nil {
		t.Fatalf("%v: %s", r.res.Err, r.stderr)
	}
}
