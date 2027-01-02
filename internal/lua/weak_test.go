// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import "testing"

// covers: LUA-WEAK-001
func TestWeakTables(t *testing.T) {
	for label, script := range map[string]string{
		"keys": `local w=setmetatable({},{__mode="k"})
 local keep={}
 w[keep]=2
 local function write() w[{}]=1 end
 write()
 collectgarbage()
 local count=0
 for k,v in pairs(w) do count=count+1 assert(k==keep and v==2) end
 assert(count==1 and w[keep]==2)`,
		"values": `local a={1}
 local mt={__mode="v"}
 local w=setmetatable({a},mt)
 assert(getmetatable(w)==mt)
 local function write() table.insert(w,{2}) w.a=function()end end
 write()
 collectgarbage()
 assert(w.a==nil and w[2]==nil and #w==1)
 assert(w[1]==a and rex.json.encode(w)=="[[1]]")
 assert(table.remove(w)==a and next(w)==nil)`,
		"both": `local w=setmetatable({},{__mode="kv"})
 local x={3}
 rawset(w,"held",x)
 w.keep="text"
 w[false]=true
 local function write()
   w[{}]={1}
   w.gone={}
 end
 write()
 collectgarbage()
 assert(w.gone==nil and w[false] and w.keep=="text")
 assert(rawget(w,"held")==x)
 local n=0 for key,v in pairs(w)do n=n+1 end assert(n==3)
 assert(setmetatable(w,nil)==w)
 collectgarbage()
 assert(w.held==x and getmetatable(w)==nil)`,
		"methods": `local mt={__mode="k",__index={fallback=3}}
 local w=setmetatable({5,6},mt)
 assert(rawget(w,"fallback")==nil and w.fallback==3)
 local sum=0 for i,v in ipairs(w) do sum=sum+v end assert(sum==11)
 table.move(w,1,2,2)
 assert(w[3]==6 and #w==3)
 assert(table.concat(w,":")=="5:5:6")
 local a,b=table.unpack(w,2,3) assert(a==5 and b==6)`,
	} {
		t.Run(label, func(t *testing.T) {
			r := runScriptT(t, script, ScriptOptions{})
			if r.res.Err != nil || r.res.Code != 0 {
				t.Errorf("%v: %s", r.res.Err, r.stderr)
			}
		})
	}
}
