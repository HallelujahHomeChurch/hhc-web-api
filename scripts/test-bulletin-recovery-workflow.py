#!/usr/bin/env python3
"""Exercise the actual bulletin recovery preflight shell with a local ARM/Job substitute."""
import test_no_cloud
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import textwrap

workflow = Path(".github/workflows/release.yml").read_text()
block = workflow.split("      - name: Verify paused bulletin recovery and terminal deployment operations\n", 1)[1].split("      - name: ", 1)[0]
shell = re.search(r"^        run: (.+)$", block, re.M)[1]
api = "fixture/api@sha256:" + "a"*64
extractor = "fixture/extractor@sha256:" + "b"*64
previous_api = "fixture/api@sha256:" + "c"*64
previous_extractor = "fixture/extractor@sha256:" + "d"*64
candidate, previous = "hhc-web-api--bulletin-123-1", "hhc-web-api--original"
pending = {"api":api,"extractor":extractor,"runtimeRelease":"a"*40}
fallback = {"api":previous_api,"extractor":previous_extractor,"runtimeRelease":"b"*40}
settings = {
    "CMS_LOCATIONS_ENABLED":"false","CMS_LOCATIONS_PREVIOUS_ENABLED":"false","CMS_LOCATIONS_VERSION":"","CMS_LOCATIONS_PREVIOUS_VERSION":"",
    "CMS_PRIVATE_SERVICE_VERSIONS":"{}","CMS_PRIVATE_SERVICE_PREVIOUS_VERSIONS":"{}","CMS_DAPR_ENABLED":"true","CMS_DAPR_PREVIOUS_ENABLED":"true",
    "PREVIOUS_WORKER_REVISION":"","PREVIOUS_WORKER_IMAGE_REF":"","PREVIOUS_WATERMARK_JOB_IMAGE_REF":previous_api,"PREVIOUS_WATERMARK_JOB_RELEASE":fallback["runtimeRelease"],
    "BULLETIN_WORKER_IDENTITY_ENABLED":"false","BULLETIN_WORKER_ASSET_AUTH":"dapr","BULLETIN_WATERMARK_PRIVACY_VERSION":"fixture","RUNTIME_CPU":"0.5","RUNTIME_MEMORY":"1Gi",
    "BULLETIN_EXTRACTOR_ASSET_AUDIENCE":"api://fixture","PDF_ROUTE_CHANGED":"false",
}
saved = {"generation":"123-1","pending":pending,"release":fallback,"rollbackStarted":False,"fallbackProtected":True,
         "capture":{"revision":previous,"candidateRevision":candidate,"attempts":[{"generation":"123-1","revision":candidate,"release":pending}],
                    "recovery":{"settings":settings,"watermarkStarted":True}}}

FAKE = r'''
import base64, hashlib, json, os, re, sys
from pathlib import Path
args = sys.argv[1:]
root=Path(os.environ["STUB_ROOT"])
with open(root/"calls","a") as out: out.write(json.dumps(args)+"\n")
fixture=json.loads((root/"fixture.json").read_text())
def value(flag): return args[args.index(flag)+1]
def result(data): print(json.dumps(data))
if args[:3] == ["containerapp","job","start"]:
    override=json.loads(Path(value("--yaml")).read_text())
    raw=override["containers"][0]["args"][3]
    action=override["containers"][0]["args"][1]
    request=json.loads(raw)
    if action=="record-bulletin-recovery":
        for attempt in fixture["saved"]["capture"]["attempts"]:
            if attempt["revision"]==request["revision"] and attempt["generation"]==request["generation"]:
                attempt["recoveryStarted"]=True
                fixture["saved"]["capture"]["recovery"]["watermarkForwardRevision"]=""
        (root/"fixture.json").write_text(json.dumps(fixture))
    elif action=="pin-watermark-recovery":
        recovery=fixture["saved"]["capture"]["recovery"]
        identity=request["watermarkJobIdentity"]
        if recovery.get("watermarkRecoveryIdentity",identity)!=identity:
            (root/"status").write_text("Failed")
        else:
            recovery["watermarkRecoveryIdentity"]=identity
            recovery["watermarkRecoveryRevision"]=request["revision"]
            (root/"fixture.json").write_text(json.dumps(fixture))
    elif action=="authorize-watermark-rollback":
        recovery=fixture["saved"]["capture"]["recovery"]
        recovery["watermarkRollbackAttempts"]=[request["revision"]]
        (root/"fixture.json").write_text(json.dumps(fixture))
    else:
        assert action=="snapshot", "unexpected mutating control"
    (root/"action").write_text(action)
    (root/"request").write_text(raw)
    result("migration-fixture")
elif args[:4] == ["containerapp","job","execution","show"]:
    result((root/"status").read_text() if (root/"status").exists() else "Succeeded")
elif args[:4] == ["containerapp","job","logs","show"]:
    raw=(root/"request").read_text()
    print("BULLETIN_CUTOVER_CONTROL "+(root/"action").read_text()+" "+hashlib.sha256(raw.encode()).hexdigest())
    encoded=base64.b64encode(json.dumps(fixture["saved"]).encode()).decode()
    print("BULLETIN_CUTOVER_SNAPSHOT 1/1 "+encoded)
elif args[:3] == ["deployment","group","show"]:
    status=fixture["deployments"].get(value("-n"),"Absent")
    if status=="Absent":
        print("(DeploymentNotFound)",file=sys.stderr);sys.exit(3)
    if "parameters.watermarkWorkerImage" in value("--query"):
        result(fixture["watermark_deployment"])
    else:
        result(status)
elif args[:3] == ["containerapp","job","show"] and value("-n")=="migration":
    result({"containers":[{"name":"hhc-web-migrate","image":fixture["pending"]["api"],"command":["/hhc-web-migrate"],
                           "env":[],"resources":{"cpu":0.5,"memory":"1Gi"}}]})
elif args[:3] == ["containerapp","revision","show"]:
    result({"template":{"containers":[{"image":fixture["images"][value("--revision")][0],
                                       "env":[{"name":"RELEASE","value":fixture["images"][value("--revision")][1]}]}]}})
elif args[:3] == ["containerapp","job","show"]:
    current=fixture["extractor"] if value("-n")=="hhc-web-bulletin-extractor" else fixture["watermark"]
    result({"template":{"containers":[{"image":current[0],"env":[{"name":"RELEASE","value":current[1]}]}]},"configuration":{"triggerType":"Event","eventTriggerConfig":{"scale":{"maxExecutions":20}}}})
elif args[:2] == ["containerapp","show"]:
    result(fixture["state"])
elif args[:2] == ["containerapp","list"] or args[:3]==["containerapp","job","list"]:
    name=re.search("name=='([^']+)'",value("--query"))[1]
    state=fixture["resources"].get(name)
    result([{"name":name,"state":state}] if state else [])
else:
    raise AssertionError(args)
'''

def run_case(name, change, expected, repeat=False, drift=False, authorize=False, recovery_started=False, no_recovery_record=False):
    import copy
    fixture = {"saved":copy.deepcopy(saved),"pending":pending,
               "deployments":{"hhc-web-runtime-123-1":"Succeeded","hhc-web-bulletin-worker-123-1":"Succeeded"},
               "images":{candidate:[api,pending["runtimeRelease"]],previous:[previous_api,fallback["runtimeRelease"]]},
               "state":{"ready":candidate,"latest":candidate},
               "resources":{"hhc-web-api":"Succeeded","hhc-web-bulletin-extractor":"Succeeded","hhc-web-bulletin-watermark":"Succeeded"},
               "extractor":[extractor,pending["runtimeRelease"]],"watermark":[previous_api,fallback["runtimeRelease"]],
               "watermark_deployment":{"image":api,"release":pending["runtimeRelease"],"deployJob":True}, "classification":"0"}
    change(fixture)
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        (root/"fixture.json").write_text(json.dumps(fixture))
        cli=root/"az"
        cli.write_text("#!"+sys.executable+"\n"+textwrap.dedent(FAKE))
        cli.chmod(0o700)
        env={**os.environ, **settings,"STUB_ROOT":tmp,"PATH":tmp+os.pathsep+os.environ["PATH"],
             "GITHUB_ENV":str(root/"env"),"RUNNER_TEMP":tmp,"RESOURCE_GROUP":"fixture",
             "API_APP_NAME":"hhc-web-api","MIGRATION_JOB_NAME":"migration",
             "IMAGE_REF":api,"WATERMARK_IMAGE_REF":api,"EXTRACTOR_IMAGE_REF":extractor,"GITHUB_SHA":pending["runtimeRelease"],
             "GITHUB_RUN_ID":"123","GITHUB_RUN_ATTEMPT":"1","PREVIOUS_IMAGE_REF":previous_api,
             "PREVIOUS_EXTRACTOR_IMAGE_REF":previous_extractor,"BULLETIN_RUNTIME_RECOVERY_RESULT":fixture["classification"]}
        env.update(fixture.get("local_settings", {}))
        result=subprocess.run(["bash","-ec",shell],env=env,capture_output=True,text=True,timeout=30)
        output=(root/"env").read_text() if (root/"env").exists() else ""
        if expected is None:
            assert result.returncode != 0 and not output, (name,result.stdout,result.stderr,output)
        else:
            assert result.returncode == 0 and f"BULLETIN_WATERMARK_RECOVERY_NEEDED={expected}" in output,(name,result.stderr,output)
        if repeat:
            # Each later workflow step runs in a fresh shell. Only GITHUB_ENV survives.
            for step in ("Restore previous extractor trigger and image", "Roll back failed runtime"):
                step_block=workflow.split("      - name: "+step+"\n",1)[1].split("      - name: ",1)[0]
                preflight=re.search(r"^          (python3 scripts/bulletin-cutover-release.py preflight-recovery)$",step_block,re.M)[1]
                later={k:v for k,v in env.items() if k!="BULLETIN_RUNTIME_RECOVERY_RESULT"}
                later.update(line.split("=",1) for line in (root/"env").read_text().splitlines())
                result=subprocess.run(["bash","-ec",preflight],env=later,capture_output=True,text=True,timeout=30)
                assert result.returncode == 0, (name,step,result.stderr)
        if no_recovery_record:
            state=json.loads((root/"fixture.json").read_text())["saved"]["capture"]
            assert not any(a.get("recoveryStarted") for a in state["attempts"]), state
        if recovery_started:
            state=json.loads((root/"fixture.json").read_text())["saved"]["capture"]
            assert any(a["revision"]==state["candidateRevision"] and a.get("recoveryStarted") for a in state["attempts"]), state
        if authorize:
            later={**env,**dict(line.split("=",1) for line in output.splitlines())}
            authorization=workflow.split("      - name: Authorize durable watermark recovery attempt\n",1)[1].split("      - name: ",1)[0]
            command=re.search(r"^        run: (.+)$",authorization,re.M)[1]
            result=subprocess.run(["bash","-ec",command],env=later,capture_output=True,text=True,timeout=30)
            assert result.returncode == 0, (name,result.stdout,result.stderr)
            assert "BULLETIN_WATERMARK_JOB_IDENTITY=" in (root/"env").read_text()
        if drift:
            state=json.loads((root/"fixture.json").read_text())
            state["watermark"]=[api,pending["runtimeRelease"]]
            (root/"fixture.json").write_text(json.dumps(state))
            later={**env,**dict(line.split("=",1) for line in output.splitlines())}
            authorization=workflow.split("      - name: Authorize durable watermark recovery attempt\n",1)[1].split("      - name: ",1)[0]
            command=re.search(r"^        run: (.+)$",authorization,re.M)[1]
            # A new runner first reads the persisted pin, even without old GITHUB_ENV.
            retry=subprocess.run(["bash","-ec",shell],env=env,capture_output=True,text=True,timeout=30)
            assert retry.returncode != 0, (name,retry.stdout,retry.stderr)
            result=subprocess.run(["bash","-ec",command],env=later,capture_output=True,text=True,timeout=30)
            assert result.returncode != 0, (name,result.stdout,result.stderr)
            after=json.loads((root/"fixture.json").read_text())
            assert not after["saved"]["capture"]["recovery"].get("watermarkRollbackAttempts"), after
        print(name, "refused" if expected is None else f"watermark recovery={expected}")

run_case("pending healthy", lambda f:None, "1")
run_case("old ARM write Running", lambda f:f["deployments"].update({"hhc-web-runtime-123-1":"Running"}), None)
run_case("resource provisioning Running", lambda f:f["resources"].update({"hhc-web-api":"Updating"}), None)
run_case("runtime classification unknown", lambda f:f.update(classification="20"), None)
run_case("open receipt lost", lambda f:f.update(saved={}), None)
run_case("stale generation", lambda f:f["saved"].update(generation="122-1"), None, no_recovery_record=True)
run_case("wrong pending candidate", lambda f:f["saved"]["pending"].update(runtimeRelease="e"*40), None, no_recovery_record=True)
run_case("local original settings mismatch", lambda f:f.update(local_settings={"PREVIOUS_WATERMARK_JOB_RELEASE":"e"*40}), None, recovery_started=True)

def later_candidate(f):
    revision = "hhc-web-api--bulletin-123-2"
    capture = f["saved"]["capture"]
    capture["candidateRevision"] = revision
    capture["attempts"].append({"generation":"123-1","revision":revision,"release":pending})
    f["local_settings"] = {"PREVIOUS_WATERMARK_JOB_RELEASE":"e"*40, "CANDIDATE_REVISION":candidate}
run_case("same-generation earlier attempt", later_candidate, None, no_recovery_record=True)

def explicit_resume(f, revision=candidate):
    f["local_settings"] = {"GITHUB_RUN_ATTEMPT":"2", "BULLETIN_CUTOVER_GENERATION":"123-1",
                           "BULLETIN_PREDECESSOR_RESTORED":"1", "BULLETIN_RECOVERY_REQUIRED":"1",
                           "BULLETIN_CAPTURED_CANDIDATE_REVISION":revision}
run_case("resume captured attempt", explicit_resume, "1", recovery_started=True)
run_case("resume without captured attempt", lambda f:explicit_resume(f, ""), None, no_recovery_record=True)
run_case("resume with wrong captured attempt", lambda f:explicit_resume(f, "hhc-web-api--bulletin-123-2"), None, no_recovery_record=True)

def resume_mismatch(f):
    explicit_resume(f)
    f["local_settings"]["PREVIOUS_WATERMARK_JOB_RELEASE"] = "e"*40
run_case("captured resume with settings mismatch", resume_mismatch, None, recovery_started=True)

def fresh_after_capture(f):
    later_candidate(f)
    f["local_settings"].update(GITHUB_RUN_ATTEMPT="2", BULLETIN_CUTOVER_GENERATION="123-1",
                               BULLETIN_PREDECESSOR_RESTORED="1", BULLETIN_RECOVERY_REQUIRED="0",
                               BULLETIN_CAPTURED_CANDIDATE_REVISION=candidate,
                               CANDIDATE_REVISION="hhc-web-api--bulletin-123-2")
run_case("fresh attempt with older capture", fresh_after_capture, None, recovery_started=True)


run_case("wrong extractor", lambda f:f.update(extractor=[previous_api,"b"*40]), None)
run_case("marker before submission", lambda f:f["deployments"].pop("hhc-web-bulletin-worker-123-1"), "0")
run_case("marker and missing original watermark", lambda f:(f["deployments"].pop("hhc-web-bulletin-worker-123-1"),f["resources"].pop("hhc-web-bulletin-watermark")), None)
def rollback_resume(f):
    restored="hhc-web-api--rollback-123-1"
    f["saved"]["rollbackStarted"]=True
    f["saved"]["capture"]["rollbackRevision"]=restored
    f["images"][restored]=[previous_api,fallback["runtimeRelease"]]
    f["state"]={"ready":restored,"latest":restored}
    f["classification"]=""
run_case("protected rollback resume", rollback_resume, "1")

run_case("foreign watermark Job with terminal deployment", lambda f:f.update(watermark=[extractor,pending["runtimeRelease"]]), None)
run_case("owned candidate Job", lambda f:f.update(watermark=[api,pending["runtimeRelease"]]), "1")
run_case("candidate image wrong release", lambda f:f.update(watermark=[api,"e"*40]), None)
run_case("fresh step environment classification 10", lambda f:f.update(classification="10"), "1", repeat=True)
run_case("fresh step environment explicit skipped", rollback_resume, "1", repeat=True)

run_case("candidate deployment wrong pinned image", lambda f:(f.update(watermark=[extractor,pending["runtimeRelease"]]), f["watermark_deployment"].update(image=extractor)), None)
run_case("candidate deployment missing Job parameter", lambda f:(f.update(watermark=[api,pending["runtimeRelease"]]), f["watermark_deployment"].update(deployJob=False)), None)
def historical_watermark(f):
    prior = {"api":previous_api,"extractor":previous_extractor,"runtimeRelease":"e"*40}
    f["saved"]["capture"]["attempts"].append({"generation":"122-1","revision":"hhc-web-api--bulletin-122-1","release":prior})
    f["deployments"]["hhc-web-bulletin-worker-122-1"]="Failed"
    f["watermark_deployment"]={"image":extractor,"release":prior["runtimeRelease"],"deployJob":True}
    f["watermark"]=[extractor,prior["runtimeRelease"]]
run_case("persisted historical watermark deployment", historical_watermark, "1")

run_case("original digest with unknown RELEASE", lambda f:f.update(watermark=[previous_api,"e"*40]), None, recovery_started=True)
run_case("different owned Job after first preflight", lambda f:None, "1", drift=True, recovery_started=True)

run_case("unchanged pinned Job authorizes", lambda f:None, "1", authorize=True)

# Exercise the actual capture shell, including the predecessor image resolver.
capture=workflow.split("      - name: Capture rollback revision\n",1)[1].split("      - name: ",1)[0]
resolver=capture.split("          resolve_image_ref() {",1)[1].split("\n          az containerapp show",1)[0]
watermark_capture=capture.split("          watermark_jobs=",1)[1].split("          if [[ \"$worker_apps\"",1)[0]
script="set -euo pipefail\nresolve_image_ref() {"+resolver+"\nwatermark_jobs="+watermark_capture
for name, rows, accepted in (
    ("known original identity", [{"containers":[{"image":previous_api,"releases":[{"value":fallback["runtimeRelease"],"secretRef":None}]}]}], True),
    ("missing original RELEASE", [{"containers":[{"image":previous_api,"releases":[]}]}], False),
    ("duplicate original RELEASE", [{"containers":[{"image":previous_api,"releases":[{"value":fallback["runtimeRelease"]},{"value":fallback["runtimeRelease"]}]}]}], False),
    ("existing Job empty image", [{"containers":[{"image":"","releases":[{"value":fallback["runtimeRelease"]}]}]}], False),
    ("Job absent", [], True),
):
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp);cli=root/"az";cli.write_text("#!"+sys.executable+"\nimport os; print(os.environ['FIXTURE_JOB_ROWS'])\n");cli.chmod(0o700)
        env={**os.environ,"PATH":tmp+os.pathsep+os.environ["PATH"],"GITHUB_ENV":str(root/"env"),"RESOURCE_GROUP":"fixture","WATERMARK_JOB_NAME":"hhc-web-bulletin-watermark","FIXTURE_JOB_ROWS":json.dumps(rows)}
        result=subprocess.run(["bash","-ec",script],env=env,capture_output=True,text=True,timeout=30)
        assert (result.returncode==0)==accepted,(name,result.stderr)
        if accepted and rows: assert f"PREVIOUS_WATERMARK_JOB_RELEASE={fallback['runtimeRelease']}" in (root/"env").read_text()
        if not accepted: assert not (root/"env").exists()
        print("capture",name,"accepted" if accepted else "refused")
