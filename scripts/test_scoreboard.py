"""Exercise exact embedded scoreboard selection, without a browser or backend writes."""
import subprocess
import unittest
from pathlib import Path

class ScoreboardTest(unittest.TestCase):
    def test_selection_is_evidence_based(self):
        html=Path("index.html").read_text()
        src=html.split("// SCOREBOARD_MODEL_START",1)[1].split("// SCOREBOARD_MODEL_END",1)[0]
        js=src+r"""
const assert=require("node:assert/strict");
const loop={id:"l",name:"Triage",trigger:"schedule",enabled:true,next_run:200,runs:[]};
const system={id:"s",name:"Queue",goal:"Keep focused",loops:[loop]};
const mission={outcomes:[],proposals:[],live_bindings:[]};
let s=scoreboardSummary(system,mission,"",100);
assert.equal(s.status,"Scheduled");
assert.equal(s.outcome.label,"No recent verified outcome");
assert.equal(s.next.text,"Triage");
assert.equal(s.next.time,200);
s=scoreboardSummary(system,mission,"",201);
assert.equal(s.status,"Due");
assert.equal(s.next.label,"Due");
assert.equal(s.next.handoffMissing,"No reported handoff");
const dry={id:"dry",status:"dry-run",dry:true,started:110,finished:111};
s=scoreboardSummary({...system,loops:[{...loop,runs:[dry]}]},mission,"",120);
assert.equal(s.outcome.detail,"No real completion in recent receipts");
const success={id:"r",status:"succeeded",dry:false,started:90,finished:95};
s=scoreboardSummary({...system,loops:[{...loop,runs:[success]}]},mission,"",100);
assert.equal(s.outcome.label,"No recent verified outcome");
assert.equal(s.outcome.detail,"Latest recent real command: succeeded");
const o={outcome:"Candidate selected",evidence:"Synthetic evidence",blocker:"Needs human decision",next_action:"Review draft",created_at:95,verified_effect:null};
s=scoreboardSummary(system,{...mission,outcomes:[o]},"",100);
assert.equal(s.outcome.label,"Reported · not independently verified");
assert.equal(s.next.label,"Last reported blocker");
assert.equal(s.next.text,"Needs human decision");
assert.equal(s.next.detail,"Reported next: Review draft");
assert.equal(s.next.owner,"Action owner not recorded");
assert.equal(s.next.wake,null);assert.equal(s.next.missionWake.name,"Triage");
s=scoreboardSummary({...system,loops:[{...loop,enabled:false,next_run:null}]},{...mission,outcomes:[o]},"",100);
assert.equal(s.status,"Reported blocker");assert.equal(s.next.wake,null);
s=scoreboardSummary(system,{...mission,outcomes:[{...o,verified_effect:96}]},"",100);
assert.equal(s.outcome.label,"Verification recorded");
s=scoreboardSummary(system,{...mission,outcomes:[{...o,outcome:"Older verified",created_at:90,verified_effect:91},{...o,outcome:"Newest report",created_at:99,verified_effect:null}]},"",100);
assert.equal(s.outcome.text,"Newest report");assert.equal(s.outcome.label,"Reported · not independently verified");
assert.equal(s.outcome.time,99);
s=scoreboardSummary(system,{...mission,outcomes:[o]},"unavailable",100);
assert.equal(s.status,"Unavailable");
assert.equal(s.outcome.label,"Last known · workspace unavailable");
assert.equal(s.next.label,"Evidence unavailable");
s=scoreboardSummary(system,null,"",100);
assert.equal(s.status,"Checking");
const failed={id:"f",status:"timed-out",dry:false,started:96,finished:97};
s=scoreboardSummary({...system,loops:[{...loop,runs:[dry,failed,success]}]},mission,"",120);
assert.equal(s.status,"Attention");assert.equal(s.next.target.rid,"f");
const recovered={...success,id:"new",started:98,finished:99};
s=scoreboardSummary({...system,loops:[{...loop,runs:[recovered,failed]}]},mission,"",100);
assert.equal(s.status,"Scheduled"); // latest real success supersedes execution warning, not business verification.
s=scoreboardSummary(system,{...mission,proposals:[{status:"pending",definition:{name:"New triage"},created_at:100}]},"",100);
assert.equal(s.status,"Review pending");assert.equal(s.next.target.kind,"inbox");
s=scoreboardSummary(system,{...mission,live_bindings:[{status:"held",loop_id:"l",review_required:true,held_reason:"Exact owner review required"}]},"",100);
assert.equal(s.status,"Review required");assert.equal(s.next.text,"Exact owner review required");
s=scoreboardSummary({...system,loops:[]},mission,"",100);
assert.equal(s.status,"No loops");assert.equal(s.next.text,"No loops configured");
s=scoreboardSummary({...system,loops:[{...loop,enabled:false,next_run:null}]},mission,"",100);
assert.equal(s.status,"Idle");assert.equal(s.next.label,"No continuation recorded");
const handoff={id:"h",status:"pending",next_action:"Compare synthetic bytes",acceptance:"SHA matches",created_at:99,claimed_by:"",source_run_id:"r"};
const paused={...system,loops:[{...loop,enabled:false,next_run:null}]};
s=scoreboardSummary(paused,{...mission,handoffs:[handoff]},"",100);
assert.equal(s.status,"Needs assignment");assert.equal(s.next.owner,"Unassigned");assert.equal(s.next.text,"Compare synthetic bytes");assert.equal(s.next.detail,"Acceptance: SHA matches");assert.equal(s.next.wake,null);
const claimed={...handoff,status:"claimed",claimed_by:"a",claimed_at:100,verification_loop_id:"l"};
s=scoreboardSummary(paused,{...mission,handoffs:[claimed],agents:[{id:"a",name:"Verifier",expires_at:120}]},"",100);
assert.equal(s.status,"Claimed");assert.equal(s.next.owner,"Claimed by Verifier");assert.equal(s.next.wake,null);
s=scoreboardSummary(paused,{...mission,handoffs:[claimed],agents:[{id:"a",name:"Verifier",expires_at:99}]},"",100);
assert.equal(s.next.owner,"Claimed by Verifier (expired)");assert.equal(s.status,"Review required");
const done={...claimed,status:"completed",resolved_at:102,resolution_evidence:"Compared",verified_effect:null};
s=scoreboardSummary(paused,{...mission,handoffs:[done],outcomes:[o]},"",103);
assert.equal(s.status,"Handoff gap");assert.equal(s.next.label,"Completed · receipt unavailable");assert.match(s.next.reason,/not available/);assert.equal(s.next.handoffMissing,"No further handoff recorded");
const held={...claimed,status:"held",resolved_at:103,resolution_evidence:"Artifact unknown"};
s=scoreboardSummary(paused,{...mission,handoffs:[held,done]},"",104);
assert.equal(s.status,"Handoff held");assert.match(s.next.detail,/Artifact unknown/);
s=scoreboardSummary(paused,{...mission,handoffs:[held]},"unavailable",104);
assert.equal(s.status,"Unavailable");assert.equal(s.next.text,"Workspace could not be refreshed.");
s=scoreboardSummary(paused,{...mission,handoffs:[{...handoff,status:"unexpected"}]},"",100);
assert.equal(s.status,"Unknown");

"""
        subprocess.run(["node","-e",js],check=True)

    def test_completion_and_continuation_guard(self):
        html=Path("index.html").read_text()
        src=html.split("// SCOREBOARD_MODEL_START",1)[1].split("// SCOREBOARD_MODEL_END",1)[0]
        js=src+r"""
const assert=require("node:assert/strict");
const unrelated={id:"other",name:"Unrelated wake",trigger:"schedule",enabled:true,dry:false,next_run:130,version:1,runs:[]};
const verifier={id:"check",name:"Verifier",trigger:"manual",enabled:false,dry:true,version:4,runs:[]};
const system={id:"s",name:"Queue",goal:"Test",loops:[unrelated,verifier]};
const agent={id:"a",name:"Reviewer",expires_at:200,revoked_at:null};
const h={id:"h",status:"claimed",next_action:"Inspect exact artifact",acceptance:"Compare SHA",created_at:95,claimed_at:98,claimed_by:"a",verification_loop_id:"check",verification_version:4,verification_digest:"digest"};
const mission={outcomes:[],proposals:[],live_bindings:[],agents:[agent],handoffs:[h]};
let s=scoreboardSummary(system,mission,"",100);
assert.equal(s.next.wake,null); // unrelated scheduled loop is not a handoff wake
assert.equal(s.next.missionWake.name,"Unrelated wake");
assert.match(s.next.ownerAction,/explicitly run|schedule the verifier/i);
assert.match(s.next.reason,/no scheduled verification/i);
const exact={...verifier,trigger:"schedule",enabled:true,dry:false,next_run:160};
s=scoreboardSummary({...system,loops:[unrelated,exact]},mission,"",100);
assert.equal(s.next.wake.name,"Verifier");assert.equal(s.next.wake.time,160);
assert.match(s.next.reason,/schedule recorded/i);
for(const bad of [{...agent,expires_at:99},{...agent,revoked_at:99}]){
 s=scoreboardSummary({...system,loops:[unrelated,exact]},{...mission,agents:[bad]},"",100);
 assert.equal(s.status,"Review required");assert.equal(s.next.wake,null);assert.match(s.next.ownerAction,/hold|review/i);
}
s=scoreboardSummary({...system,loops:[unrelated,{...exact,version:5}]},mission,"",100);
assert.equal(s.status,"Review required");assert.equal(s.next.wake,null);assert.match(s.next.reason,/revision changed/i);
const done={...h,status:"completed",resolved_at:105,verification_run_id:"v",resolution_evidence:"Compared local bytes",verified_effect:null};
s=scoreboardSummary(system,{...mission,handoffs:[done]},"",106);
assert.equal(s.next.label,"Completed · receipt unavailable");assert.match(s.next.ownerAction,/inspect|review/i);assert.equal(s.next.wake,null);
const vr={id:"v",started:99,status:"succeeded",dry:false,exit_code:0,finished:104,version:4,executor_digest:"digest"};
s=scoreboardSummary({...system,loops:[unrelated,{...exact,runs:[vr]}]},mission,"",106);
assert.equal(s.next.wake,null);assert.match(s.next.ownerAction,/do not repeat/);
s=scoreboardSummary({...system,loops:[unrelated,{...verifier,runs:[vr]}]},{...mission,handoffs:[done]},"",106);
assert.equal(s.next.label,"Completed · reported");assert.match(s.next.reason,/not independently verified/i);assert.equal(s.next.text,"No next action recorded");assert.equal(s.next.wake,null);
const outcome={run_id:"r",loop_id:"other",outcome:"Done",evidence:"",next_action:"Review PR",blocker:"",created_at:101,verified_effect:null};
s=scoreboardSummary(system,{...mission,handoffs:[],outcomes:[outcome]},"",106);
assert.equal(s.outcome.label,"Reported · evidence missing");assert.equal(s.status,"Handoff gap");assert.equal(s.next.wake,null);assert.match(s.next.ownerAction,/assign/i);
s=scoreboardSummary({...system,loops:[{...unrelated,runs:[{id:"running",status:"running",started:105,dry:false}]},verifier]},{...mission,handoffs:[],outcomes:[outcome]},"",106);
assert.equal(s.status,"Running");assert.equal(s.next.wake,null);
s=scoreboardSummary(system,{...mission,handoffs:[],outcomes:[{...outcome,blocker:"Approval unavailable"}]},"",106);
assert.equal(s.status,"Reported blocker");assert.match(s.next.reason,/not independently verified/i);assert.match(s.next.ownerAction,/verify/i);
"""
        subprocess.run(["node","-e",js],check=True)

    def test_scoreboard_timeout_and_freshness(self):
        html=Path("index.html").read_text()
        src=html.split("// SCOREBOARD_FETCH_START",1)[1].split("// SCOREBOARD_FETCH_END",1)[0]
        js=src+r"""
const assert=require("node:assert/strict");
const SCOREBOARD_TIMEOUT_MS=5,SCOREBOARD_REFRESH_MS=30,missionPath=id=>'/api/missions/'+id;let scoreboardStatePending=null;
(async()=>{
 global.fetch=(_,opts)=>new Promise((resolve,reject)=>opts.signal.addEventListener('abort',()=>reject(new Error('aborted'))));
 await assert.rejects(fetchScoreboardMission('s'),/aborted/);
 const pending=readScoreboardState();assert.equal(readScoreboardState(),pending);await assert.rejects(pending,/aborted/);assert.equal(scoreboardStatePending,null);
 global.fetch=async()=>({ok:true,json:async()=>({system_id:'s',outcomes:[]})});
 assert.equal((await fetchScoreboardMission('s')).system_id,'s');assert.equal((await readScoreboardState()).system_id,'s');assert.equal(scoreboardStatePending,null);
 assert.equal(scoreboardError({checked:10,error:false},45),false);
 assert.equal(scoreboardError({checked:10,error:false},46),true);
 assert.equal(scoreboardError({checked:46,error:true},46),true);
})().catch(e=>{console.error(e);process.exitCode=1});
"""
        subprocess.run(["node","-e",js],check=True,timeout=5)

if __name__=="__main__":
    unittest.main()
