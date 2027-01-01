#!/usr/bin/env python3
import base64
import copy
import hashlib
from urllib.parse import urlsplit
import tempfile
import json
import runpy
from pathlib import Path

import test_no_cloud  # Block unexpected live CLI calls.

module = runpy.run_path(str(Path(__file__).with_name("bulletin-cutover-release.py")))
api = "fixture/api@sha256:" + "a" * 64
extractor = "fixture/extractor@sha256:" + "b" * 64
prior_api = "fixture/api@sha256:" + "c" * 64
prior_extractor = "fixture/extractor@sha256:" + "d" * 64
revisions = [{"name": "new", "active": True, "images": [api]},
             {"name": "previous", "active": False, "images": [prior_api]}]
replicas = {"new": ["current"], "previous": []}
executions = [{"name":"old-execution","status":"Succeeded","images":[prior_extractor]},
              {"name":"wake","status":"Succeeded","images":[extractor]}]
event = {"parallelism":1,"scale":{"maxExecutions":1,"rules":[{"type":"azure-queue","metadata":{"queueName":"bulletin-extraction"}}]}}


release = "f" * 40

def resource_row(row, kind):
    properties = {"template":{"containers":[{"image": image, "env":[{"name":"RELEASE","value":release}]} for image in row.get("images",[])]}}
    if kind == "revisions":
        properties["active"] = row.get("active")
    else:
        properties["status"] = row.get("status")
    return {"name":row["name"],"properties":properties}

def evidence(revs=revisions, reps=replicas, execs=executions, job_images=None, ready="new", trigger="Event", config=event, late=None, silent=None):
    reads = 0
    def query(*args):
        nonlocal reads
        if args[:2] == ("containerapp", "show"):
            return {"ready": ready, "latest": "new"}
        if args[:3] == ("containerapp","revision","list"):
            return [{"name":row["name"],"active":row.get("active")} for row in revs]
        if args[:4] == ("containerapp","job","execution","list"):
            return [{"name":row["name"],"status":row["status"]} for row in (execs or [])+([silent] if silent else [])]
        if args[:3] == ("containerapp", "job", "show"):
            return {"images":[extractor] if job_images is None else job_images,"trigger":trigger,"event":config if trigger=="Event" else None,"schedule":config if trigger=="Schedule" else None,"release":release}
        if args[:2] == ("rest","--method"):
            parsed=urlsplit(args[args.index("--url")+1])
            path=parsed.path
            if path.endswith("/replicas"):
                return {"value":[{"name":r} for r in reps[path.split("/")[-2]]]}
            kind=path.split("/")[-1]
            items=revs if kind=="revisions" else execs
            if kind=="executions" and not parsed.query.startswith("page="):
                reads+=1
            if kind=="executions" and late and reads>1:
                items=items+[late]
            if items is None: return {"value":None}
            # Force every list to expose an actual continuation.
            offset=int(parsed.query.split("=")[1]) if parsed.query.startswith("page=") else 0
            rows=[resource_row(row,kind) for row in items[offset:offset+1]]
            result={"value":rows}
            if offset+1<len(items):
                result["nextLink"]=f"https://management.azure.com{path}?page={offset+1}"
            return result
        raise AssertionError(args)
    return query


def prove(query, expected="new"):
    return module["inventory"]("group", "api", "extractor", api, extractor, "123-1", wake="wake", query=query, expected_revision=expected, release=release)


from threading import Barrier
pair = Barrier(2, timeout=5)
def concurrent_replicas(*args):
    pair.wait()
    return {"value": [{"name": "live"}]} if "/new/replicas?" in args[-1] else {"value": []}

assert module["replica_counts"]("/app", ["previous", "new"], concurrent_replicas) == {"previous": 0, "new": 1}
assert prove(evidence())["apiRevisions"][1]["replicas"] == 0
assert module["expected_inventory"]("group","api","extractor",evidence())["revisions"]==["new","previous"]
assert module["expected_inventory"]("group","api","extractor",evidence())["executions"]==[]
assert module["expected_inventory"]("group","api","extractor",evidence())["terminalExecutions"]==["old-execution","wake"]
first_page = [{"name": "new"}]
scans = iter([first_page * 2, first_page])
assert module["arm_rows"]("/executions", lambda *_: {"value": next(scans)}) == first_page
try:
    module["arm_rows"]("/executions", lambda *_: {"value": first_page * 2})
except ValueError:
    pass
else:
    raise AssertionError("persistent duplicate accepted")

between = {"name":"between-reads", "status":"Running", "images":[extractor]}
assert prove(evidence(late=between, silent=between))["executions"][-1]["name"] == between["name"]
for invalid in (
    evidence(late={**between,"images":[prior_extractor]}, silent=between),
    evidence(reps={"new": ["current"], "previous": ["lingering"]}),
    evidence(revs=[revisions[0], {**revisions[1], "active": True}]),
    evidence(revs=[{"name": "new", "images": [api]}]),
    evidence(late={"name":"late-old","status":"Running","images":[prior_extractor]}),
    evidence(silent={"name":"silently-missing","status":"Running","images":[prior_extractor]}),
    evidence(revs=[]),
    evidence(reps={"new": [], "previous": []}),
    evidence(execs=[{"name":"old-execution","status": "Running", "images": [prior_extractor]}]),
    evidence(execs=executions+[{"name":"second-page-old","status":"Running","images":[prior_extractor]}]),
    evidence(execs=[{"name":"wake","status": "Unknown", "images": [extractor]}]),
    evidence(execs=None),
    evidence(execs=[]),
    evidence(trigger="Manual"),
    evidence(config={"parallelism":1,"scale":{"maxExecutions":0,"rules":event["scale"]["rules"]}}),
    evidence(execs=[executions[0]]),
    evidence(job_images=[prior_extractor]),
    evidence(ready="previous"),
):
    try:
        prove(invalid)
    except ValueError:
        pass
    else:
        raise AssertionError("incomplete or mixed deployment accepted")

try:
    prove(evidence(), expected="other-same-image-revision")
except ValueError: pass
else: raise AssertionError("same image but wrong candidate revision accepted")
schedule={"cronExpression":"*/1 * * * *","parallelism":1,"replicaCompletionCount":1}
legacy={"properties":{"configuration":{"triggerType":"Schedule","scheduleTriggerConfig":schedule}}}
try:
    module["inventory"]("group","api","extractor",api,extractor,"123-1",rollback=True,query=evidence(trigger="Schedule",config=schedule),expected_revision="new",release=release,legacy_snapshot=legacy)
except ValueError: pass
else: raise AssertionError("unprotected Schedule fallback was accepted")

# The migration job starts with the exact candidate image, immutable args and
# secret references preserved; only its positive terminal status is accepted.
template = {"containers": [{"name": "hhc-web-migrate", "image": api,
                           "command": ["/hhc-web-migrate"],
                           "env": [{"name": "DATABASE_URL", "secretRef": "database-url"}],
                           "resources": {"cpu": 0.5, "memory": "1Gi"}}]}
for action in ("prepare", "activate", "check-rollback", "rollback"):
    payload = {"api": api, "extractor": extractor, "previousAPI": prior_api,
               "previousExtractor": prior_extractor}
    if action == "activate":
        payload["proof"] = prove(evidence())
    request = {}
    def query(*args):
        if args[:3] == ("containerapp", "job", "show"):
            return copy.deepcopy(template)
        if args[:3] == ("containerapp", "job", "start"):
            override = json.loads(Path(args[args.index("--yaml") + 1]).read_text())
            container = override["containers"][0]
            assert container["command"] == template["containers"][0]["command"]
            assert container["env"] == template["containers"][0]["env"]
            assert container["image"] == api
            assert container["args"][:3] == ["--bulletin-cutover", action, "--bulletin-cutover-input"]
            request["raw"]=container["args"][3]
            sent=json.loads(request["raw"])
            assert len(sent.pop("controlNonce"))==32 and sent==payload
            return "migration-execution"
        if args[:4] == ("containerapp", "job", "execution", "show"):
            return "Succeeded"
        raise AssertionError(args)
    def logs(*args):
        return f"BULLETIN_CUTOVER_CONTROL {action} {hashlib.sha256(request['raw'].encode()).hexdigest()}"
    module["run_control"]("group", "migration", api, action, payload, query=query, snooze=lambda _:None, logs=logs)
    try:
        module["run_control"]("group","migration",api,action,payload,query=query,snooze=lambda _:None,logs=lambda *args:"migrations complete")
    except ValueError: pass
    else: raise AssertionError("Job ignored control args but release accepted success")

def failure(*args):
    if args[:3] == ("containerapp","job","show"):
        return copy.deepcopy(template)
    if args[:3] == ("containerapp","job","start"):
        return "migration-execution"
    return "Failed"
try:
    module["run_control"]("group", "migration", api, "activate", {}, query=failure, snooze=lambda _:None)
except ValueError:
    pass
else:
    raise AssertionError("failed control treated as success")

print("bulletin cutover release simulation passed")

# Reruns restore the persisted exact private predecessor rather than the currently
# deployed (possibly mixed) candidate. A partial log cannot restore anything.
snapshot={"id":"/fixture/job","identity":{},"properties":{"configuration":{"secrets":[]},"template":{"containers":[{"image":prior_extractor,"env":[]}]}}}
settings={key:"fixture" for key in module["RECOVERY_SETTINGS"]}
settings["PREVIOUS_WATERMARK_JOB_IMAGE_REF"]=prior_api
saved={"generation":"123-1","rollbackStarted":True,"fallbackProtected":True,"release":{"api":prior_api,"extractor":prior_extractor},"capture":{"revision":"previous","candidateRevision":"candidate","snapshot":snapshot,"recovery":{"settings":settings,"watermarkStarted":True}}}
encoded=base64.b64encode(json.dumps(saved).encode()).decode()
chunks=[encoded[:len(encoded)//2],encoded[len(encoded)//2:]]
receipt="\n".join(f"private-log BULLETIN_CUTOVER_SNAPSHOT {i+1}/2 {item}" for i,item in enumerate(chunks))
assert module["parse_snapshot_logs"](receipt)==saved
for bad in (receipt.splitlines()[0],receipt+"\n"+receipt.splitlines()[0]):
    try:
        module["parse_snapshot_logs"](bad)
    except ValueError: pass
    else: raise AssertionError("incomplete snapshot accepted")
with tempfile.TemporaryDirectory() as tmp:
    env_file=Path(tmp)/"env"
    module["restore_predecessor"](saved,"123",tmp,str(env_file))
    assert json.loads((Path(tmp)/"extractor-rollback.json").read_text())==snapshot
    assert "BULLETIN_CUTOVER_GENERATION=123-1" in env_file.read_text()
    assert "BULLETIN_ROLLBACK_PENDING=1" in env_file.read_text()
    assert "BULLETIN_RECOVERY_REQUIRED=1" in env_file.read_text()
    assert "BULLETIN_WATERMARK_MAY_HAVE_CHANGED=1" in env_file.read_text()
    assert f"PREVIOUS_WATERMARK_JOB_IMAGE_REF={prior_api}" in env_file.read_text()
    for unsafe in ({**saved,"fallbackProtected":False},{**saved,"capture":{"revision":"previous","snapshot":snapshot}}):
        try:
            module["restore_predecessor"](unsafe,"123",tmp,str(env_file))
        except ValueError: pass
        else: raise AssertionError("unsafe or incomplete rollback receipt accepted")
    try:
        module["restore_predecessor"](saved,"124",tmp,str(env_file))
    except ValueError: pass
    else: raise AssertionError("unrelated run snapshot accepted")

# The original snapshot survives same-protocol repair and partially ready
# candidates. Both revision identities and CMS pins must be proven.
recovery = dict(settings, CMS_LOCATIONS_ENABLED="false", CMS_LOCATIONS_VERSION="",
                CMS_LOCATIONS_PREVIOUS_ENABLED="false", CMS_LOCATIONS_PREVIOUS_VERSION="",
                CMS_PRIVATE_SERVICE_VERSIONS="{}", CMS_PRIVATE_SERVICE_PREVIOUS_VERSIONS="{}",
                CMS_DAPR_ENABLED="true", CMS_DAPR_PREVIOUS_ENABLED="true")
repair = copy.deepcopy(saved)
repair.update(rollbackStarted=False, fallbackProtected=False, takeoverAllowed=True)
repair["capture"]["recovery"]["settings"] = recovery
repair["capture"]["attempts"] = [{"revision":"app--bulletin-123-1","release":{"api":api,"runtimeRelease":release}}]
with tempfile.TemporaryDirectory() as tmp:
    env_file = Path(tmp)/"env"
    module["restore_predecessor"](repair,"124",tmp,str(env_file))
    assert "BULLETIN_TAKEOVER_FROM=123-1" in env_file.read_text()
    assert "BULLETIN_CUTOVER_GENERATION=\n" in env_file.read_text()
    assert "BULLETIN_RECOVERY_REQUIRED=0" in env_file.read_text()

for ready, latest in (("previous","app--bulletin-123-1"), ("app--bulletin-123-1","app--bulletin-123-1"), ("previous","previous")):
    observed_state = {"ready":ready,"latest":latest}
    def serving_query(*args):
        if args[:2] == ("containerapp","show"):
            return observed_state
        revision = args[args.index("--revision")+1]
        return {"template":{"containers":[{"image":prior_api if revision=="previous" else api,
                                           "env":[{"name":"RELEASE","value":release}]}]}}
    verifications = []
    result = module["verify_serving"](repair,"group","app",query=serving_query,
                                      verify=lambda args,env:verifications.append((args,env["CMS_DAPR_ENABLED"])),status=lambda *_:"Succeeded")
    assert result["ready"]["revision"] == ready and result["latest"]["revision"] == latest
    assert verifications == [(["verify",ready] if ready==latest else ["verify-serving",ready,latest],"true")]
observed_state = {"ready":"previous","latest":"unknown"}
try:
    module["verify_serving"](repair,"group","app",query=serving_query,verify=lambda *_:None,status=lambda *_:"Succeeded")
except ValueError: pass
else: raise AssertionError("unknown pending revision permitted")
observed_state = {"ready":"previous","latest":"app--bulletin-123-1"}
repair["capture"]["recovery"]["settings"]["CMS_DAPR_ENABLED"]="false"
try:
    module["verify_serving"](repair,"group","app",query=serving_query,verify=lambda *_:None,status=lambda *_:"Succeeded")
except ValueError: pass
else: raise AssertionError("mixed incompatible CMS state permitted")

repair["capture"]["recovery"]["settings"]["CMS_DAPR_ENABLED"]="true"
try:
    module["verify_serving"](repair,"group","app",query=serving_query,verify=lambda *_:None,
                             status=lambda *_:"Running")
except ValueError: pass
else: raise AssertionError("old in-flight ARM deployment accepted")
