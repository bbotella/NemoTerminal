// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package lua

import (
	"testing"
)

// covers: LUA-PREVIEW-001
func TestPreviewLibraries(t *testing.T) {
	for label, script := range map[string]string{
		"json": `assert(rex.json.encode({rex.json.null,rex.json.array()})=="[null,[]]")
 local a=rex.json.decode('[1,null,3]',{keep_null=true})
 assert(#a==3 and a[2]==rex.json.null and rex.json.encode(a)=="[1,null,3]")
 assert(rex.json.decode("bad")==nil)`,
		"fs": `local p=rex.args.dir.."/nest"
 assert(rex.fs.mkdir(p.."/inner"))
 assert(not rex.fs.mkdir(p,{exclusive=true}))
 assert(rex.fs.write(p.."/x","hello"))
 assert(rex.fs.read(p.."/x")=="hello")
 assert(rex.fs.symlink(p.."/x",p.."/link"))
 assert(rex.fs.stat(p.."/link",{follow=false}).kind=="symlink")
 assert(rex.fs.stat(p.."/link").kind=="file")
 assert(#rex.fs.list(p)==3)
 assert(rex.fs.remove(p.."/link") and rex.fs.exists(p.."/x"))`,
		"chars": `assert(rex.text.width("界")==2)
 assert(rex.text.truncate_left("abcdef",3,"…")=="…ef")
 assert(rex.text.pad("a",3)=="a  ")
 assert(#rex.text.wrap("abc def",4)==2)
 assert(utf8.len("a界")==2 and utf8.codepoint("界")==30028)
 assert(utf8.char(30028)=="界")
 for i,v in utf8.codes("a界") do if i==2 then assert(v==30028) end end`,
		"time": `assert(rex.time.format(0)=="1970-01-01T00:00:00Z")
 assert(rex.time.parse(rex.time.format(125.5))==125.5)
 assert(rex.time_left()>0)
 local guard=assert(rex.lock("hello"))
 local second,why=rex.lock("hello")
 assert(second==nil and why=="busy")
 guard:release()
 assert(rex.lock("hello"))`,
		"profile": `rex.profile.start({interval=0.00005})
 local function add(n) local x=0 for i=1,n do x=x+i end return x end
 assert(add(200000)==20000100000)
 local x=rex.profile.stop()
 assert(x.duration>0 and x.samples>0 and #x.functions>0 and #x.lines>0)
 assert(x.lines[1].samples>0 and x.functions[1].total>0)
 assert(not rex.profile.stop())`,
		"pack": `local b=buffer.create(32)
 assert(buffer.pack(b,0,"<I4i2",500,-20)==6)
 local x,y,z=buffer.unpack(b,0,"<I4i2")
 assert(x==500 and y==-20 and z==6)
 assert(buffer.readu32(b,0)==500)
 buffer.writef64(b,2,12.5)
 assert(buffer.readf64(b,2)==12.5)
 assert(string.packsize(">I2i4")==6)
 local s=string.pack(">I2z",258,"ok")
 local a,b,c=string.unpack(">I2z",s)
 assert(a==258 and b=="ok" and c==6)
 assert(bit.tohex(bit.bswap(1))=="01000000" and bit.arshift(-2,1)==-1)`,
		"table": `local t=table.pack("a",nil,"b")
 assert(t.n==3)
 table.move(t,1,3,2,t)
 assert(t[4]=="b" and t[2]=="a")
 assert(table.remove(t,0)==nil and t[4]=="b")
 assert(string.format("%x",-1)=="ffffffffffffffff")
 assert(string.format("%u",-1)=="18446744073709551615")`,
	} {
		t.Run(label, func(t *testing.T) {
			r := runScriptT(t, script, ScriptOptions{Args: map[string]any{"dir": t.TempDir()}})
			if r.res.Err != nil || r.res.Code != 0 {
				t.Errorf("%v: %s", r.res.Err, r.stderr)
			}
		})
	}
}
