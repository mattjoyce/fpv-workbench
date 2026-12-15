// Regenerate API v1 goldens with the unmodified Python explorer and invented data.
// Run from the repository root with bun scripts/serve-oracle.ts.
import {mkdir,cp,writeFile,readFile,mkdtemp} from "node:fs/promises";
import {join,resolve} from "node:path";
const fixture=resolve("internal/serve/testdata/v1");
const record=JSON.parse(await readFile(join(fixture,"record.json"),"utf8"));
await mkdir("cache",{recursive:true});
const root=await mkdtemp(resolve("cache/oracle-"));
await mkdir(join(root,"explorer"),{recursive:true});
await cp("legacy/explorer/server.py",join(root,"explorer/server.py"));
await cp("legacy/explorer/static",join(root,"explorer/static"),{recursive:true});
const home=join(root,"home");
await mkdir(join(home,".config/secrets/anam_fpv"),{recursive:true});
await writeFile(join(home,".config/secrets/anam_fpv/reader.token"),"invented\n");
await mkdir(join(root,"work/blackbox/2026-01-02"),{recursive:true});
for(const index of [1,2]) await cp(join(fixture,"blackbox.csv"),join(root,`work/blackbox/2026-01-02/btfl_001.0${index}.csv`));
const radio="flights/2026-01-02-test/evidence/RadioLogs";
await mkdir(join(root,radio),{recursive:true});await cp(join(fixture,"radio.csv"),join(root,radio,"test.csv"));
if(process.argv.includes("--offline")){
 const code=`import importlib.util, json, sys
root, fixture = sys.argv[1:]
spec = importlib.util.spec_from_file_location("oracle", root + "/explorer/server.py")
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)
record = json.load(open(fixture + "/record.json"))
m.anam = lambda typ: record.get(typ, [])
m.anam_w = lambda: 42
sessions = sorted(m.anam("activity.session"), key=lambda s: s["at"], reverse=True)
answers = {"sessions": {"w": 42, "sessions": [{k: s.get(k) for k in ("id", "title", "at", "ended_at", "site_id", "packs")} for s in sessions]}, "session": m.session_bundle("session:test")}
answers["bb"] = json.loads(m.bb_telemetry(record["activity.flight.betaflight"][0]))
answers["tx"] = json.loads(m.tx_telemetry(record["activity.flight.edgetx"][0]))
for name, answer in answers.items():
    with open(fixture + "/" + name + ".json", "w") as f:
        json.dump(answer, f, indent=2)
        f.write(chr(10))
`;
 const child=Bun.spawn(["python3","-I","-c",code,root,fixture],{env:{...process.env,HOME:home},stdout:"inherit",stderr:"inherit"});
 process.exit(await child.exited);
}
const fake=Bun.serve({hostname:"127.0.0.1",port:0,fetch(req){
 if(req.headers.get("Authorization")!=="Bearer invented") return new Response("refused",{status:401});
 const type=new URL(req.url).searchParams.get("type")??"";
 return Response.json({w:42,entries:(record[type]??[]).map((payload:any)=>({type,status:"admitted",payload}))});
}});
const reserve=Bun.serve({hostname:"127.0.0.1",port:0,fetch(){return new Response("");}});const port=reserve.port;reserve.stop(true);
const child=Bun.spawn(["python3","-I",join(root,"explorer/server.py"),"--host","127.0.0.1","--port",String(port)],{env:{...process.env,HOME:home,FPV_ANAM:fake.url.origin},stdout:"ignore",stderr:"inherit"});
try {
 const origin=`http://127.0.0.1:${port}`;
 let ready=false;
 for(let i=0;i<100;i++){try{await fetch(origin);ready=true;break;}catch{await Bun.sleep(50);}}
 if(!ready) throw new Error("Python oracle did not start");
 for(const [name,path] of Object.entries({sessions:"/api/sessions",session:"/api/session?id=session:test",bb:"/api/bb?id=bb:first",tx:"/api/tx?id=tx:test"})){
  const response=await fetch(origin+path);if(!response.ok)throw new Error(`${path} ${response.status}`);
  await writeFile(join(fixture,name+".json"),JSON.stringify(await response.json(),null,2)+"\n");
 }
} finally {child.kill();await child.exited;fake.stop(true);}
