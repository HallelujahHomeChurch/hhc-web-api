#!/usr/bin/env python3
"""Run the actual migration binary against an explicitly empty disposable socket DB."""
import base64
import json
import os
import re
import subprocess
import sys
from datetime import datetime,timezone
from urllib.parse import parse_qs, urlsplit

import test_no_cloud

binary, dsn = sys.argv[1:]
uri = urlsplit(dsn)
host = parse_qs(uri.query).get("host", [""])[0]
if uri.scheme != "postgresql" or uri.netloc or not uri.path.startswith("/bulletin31_cli") or not host.startswith("/tmp/hhc31-") or not os.path.exists(host):
    raise SystemExit("explicit disposable bulletin cutover socket database required")


def sql(statement):
    return subprocess.check_output(["psql", dsn, "-v", "ON_ERROR_STOP=1", "-At", "-c", statement], text=True).strip()


if sql("SELECT to_regclass('public.schema_migrations') IS NULL") != "t":
    raise SystemExit("cutover CLI fixture DB is not empty")

api = "fixture/api@sha256:" + "a"*64
extractor = "fixture/extractor@sha256:" + "b"*64
prior_api = "fixture/api@sha256:" + "c"*64
prior_extractor = "fixture/extractor@sha256:" + "d"*64
payload = {"api":api,"extractor":extractor,"previousAPI":prior_api,"previousExtractor":prior_extractor,
           "runtimeRelease":"e"*40,"generation":"123-1",
           "capture":{"revision":"old","candidateRevision":"candidate","inventory":{"revisions":["old"],"executions":[]},
                      "snapshot":{"id":"/fixture/job","identity":{},"properties":{"configuration":{"secrets":[]},"template":{"containers":[{"image":prior_extractor,"env":[]}]}}}}}


payload["capture"]["recovery"]={"settings":{
    "CMS_LOCATIONS_ENABLED":"false","CMS_LOCATIONS_PREVIOUS_ENABLED":"false","CMS_LOCATIONS_VERSION":"","CMS_LOCATIONS_PREVIOUS_VERSION":"",
    "CMS_PRIVATE_SERVICE_VERSIONS":"{}","CMS_PRIVATE_SERVICE_PREVIOUS_VERSIONS":"{}","CMS_DAPR_ENABLED":"true","CMS_DAPR_PREVIOUS_ENABLED":"true",
    "PREVIOUS_WORKER_REVISION":"","PREVIOUS_WORKER_IMAGE_REF":"","PREVIOUS_WATERMARK_JOB_IMAGE_REF":prior_api,"PREVIOUS_WATERMARK_JOB_RELEASE":"d"*40,
    "BULLETIN_WORKER_IDENTITY_ENABLED":"false","BULLETIN_WORKER_ASSET_AUTH":"dapr","BULLETIN_WATERMARK_PRIVACY_VERSION":"fixture","RUNTIME_CPU":"0.5","RUNTIME_MEMORY":"1Gi",
    "BULLETIN_EXTRACTOR_ASSET_AUDIENCE":"api://fixture","PDF_ROUTE_CHANGED":"false"
},"watermarkStarted":False}


def control(action, body=payload, succeeds=True):
    result = subprocess.run([binary, "--bulletin-cutover", action, "--bulletin-cutover-input", json.dumps(body)], env={**os.environ,"DATABASE_URL":dsn}, text=True, capture_output=True, timeout=120)
    if (result.returncode == 0) != succeeds:
        raise AssertionError(f"{action}: unexpected exit {result.returncode}: {result.stderr}")
    if succeeds and f"BULLETIN_CUTOVER_CONTROL {action} " not in result.stdout:
        raise AssertionError("actual executable did not emit control receipt")
    return result


def snapshot(body=payload,run="123"):
    raw = control("snapshot",{**body,"generation":run}).stdout
    chunks = re.findall(r"BULLETIN_CUTOVER_SNAPSHOT (\d+)/(\d+) ([A-Za-z0-9+/=]+)",raw)
    assert chunks and len(chunks)==int(chunks[0][1])
    return json.loads(base64.b64decode("".join(x[2] for x in sorted(chunks,key=lambda x:int(x[0])))))


assert not snapshot()["generation"]
sql("""CREATE FUNCTION public.fixture_fail_133() RETURNS event_trigger LANGUAGE plpgsql AS $$
BEGIN
 IF EXISTS(SELECT FROM pg_event_trigger_ddl_commands() WHERE object_identity='hhc_web.bulletin_cutover_recovery') THEN
  RAISE EXCEPTION 'synthetic 133 failure';
 END IF;
END $$;
CREATE EVENT TRIGGER fixture_fail_133 ON ddl_command_end EXECUTE FUNCTION public.fixture_fail_133()""")
try:
    failed = control("prepare",succeeds=False)
    assert "synthetic 133 failure" in failed.stderr+failed.stdout,(failed.stderr,failed.stdout)
    assert sql("SELECT to_regclass('hhc_web.bulletin_cutover') IS NOT NULL")=="t"
    assert sql("SELECT EXISTS(SELECT FROM information_schema.columns WHERE table_schema='hhc_web' AND table_name='bulletin_cutover' AND column_name='generation')")=="f"
finally:
    sql("DROP EVENT TRIGGER fixture_fail_133; DROP FUNCTION public.fixture_fail_133()")
assert not snapshot()["generation"]
control("prepare")
saved = snapshot()
assert saved["generation"] == "123-1" and not saved["rollbackStarted"]
control("check-rollback",{**payload,"inventory":{"revisions":["old"],"executions":[]},"revision":"old-restored"},succeeds=False)
now=datetime.now(timezone.utc).isoformat()
proof={"generation":"123-1","startedAt":now,"observedAt":now,"triggerType":"Event","maxExecutions":1,"parallelism":1,"queue":"bulletin-extraction","wakeExecution":"wake","rollbackVerified":False,"api":api,"extractor":extractor,"revision":"candidate","runtimeRelease":"e"*40,"apiRevisions":[{"name":"candidate","image":api,"active":True,"replicas":1},{"name":"old","image":prior_api,"active":False,"replicas":0}],"executions":[{"name":"wake","image":extractor,"status":"Succeeded"}]}
control("activate",{**payload,"generation":"888-3","api":"fixture/api@sha256:"+"f"*64,"proof":proof},succeeds=False)
control("activate",{**payload,"api":"fixture/api@sha256:"+"f"*64,"proof":proof},succeeds=False)
control("activate",{**payload,"proof":proof},succeeds=False)
assert sql("SELECT paused FROM hhc_web.bulletin_cutover WHERE singleton")=="t"
control("verify-candidate",{**payload,"revision":"candidate"})
control("mark-watermark",{**payload,"revision":"candidate"})
identity={"image":prior_api,"runtimeRelease":"d"*40}
drift={"image":api,"runtimeRelease":payload["runtimeRelease"]}
control("authorize-watermark-rollback",{**payload,"revision":"123-1","capture":{"candidateRevision":"candidate"},"watermarkJobIdentity":identity},succeeds=False)
control("record-bulletin-recovery",{**payload,"revision":"candidate","generation":"999-1"},succeeds=False)
control("record-bulletin-recovery",{**payload,"revision":"candidate"})
control("verify-candidate",{**payload,"revision":"candidate"},succeeds=False)
control("confirm-watermark-forward",{**payload,"revision":"candidate"},succeeds=False)
control("activate",{**payload,"proof":proof},succeeds=False)
control("pin-watermark-recovery",{**payload,"revision":"candidate","watermarkJobIdentity":identity})
control("pin-watermark-recovery",{**payload,"revision":"candidate","watermarkJobIdentity":drift},succeeds=False)
control("authorize-watermark-rollback",{**payload,"revision":"123-1","capture":{"candidateRevision":"candidate"},"watermarkJobIdentity":drift},succeeds=False)
control("authorize-watermark-rollback",{**payload,"revision":"123-1","capture":{"candidateRevision":"candidate"},"watermarkJobIdentity":identity})
assert snapshot()["capture"]["recovery"]["watermarkRollbackPending"]
control("activate",{**payload,"proof":proof},succeeds=False)
control("confirm-watermark-forward",{**payload,"revision":"candidate"},succeeds=False)
control("mark-watermark",{**payload,"revision":"candidate"},succeeds=False)
payload["capture"]["candidateRevision"]="candidate-next"
control("prepare")
control("verify-candidate",{**payload,"revision":"candidate-next"})
control("mark-watermark",{**payload,"revision":"candidate-next"})
control("confirm-watermark-forward",{**payload,"revision":"candidate-next"})
now=datetime.now(timezone.utc).isoformat()
proof.update(startedAt=now,observedAt=now,revision="candidate-next")
proof["apiRevisions"][0]["name"]="candidate-next"
proof["apiRevisions"].append({"name":"candidate","image":api,"active":False,"replicas":0})
control("activate",{**payload,"proof":proof})
next_payload={**payload,"generation":"124-1","api":"fixture/api@sha256:"+"f"*64,"extractor":"fixture/extractor@sha256:"+"1"*64,"previousAPI":api,"previousExtractor":extractor,"previousRuntimeRelease":"e"*40,"runtimeRelease":"f"*40}
next_payload["capture"]={**payload["capture"],"revision":"candidate-next","candidateRevision":"next","inventory":{"revisions":["candidate-next"],"executions":[]}}
control("prepare",next_payload)
control("mark-watermark",{**next_payload,"revision":"next"})
control("pin-watermark-recovery",{**next_payload,"revision":"next","watermarkJobIdentity":identity})
control("authorize-watermark-rollback",{**next_payload,"revision":"124-1","capture":{"candidateRevision":"next"},"watermarkJobIdentity":identity})
control("check-rollback",{**next_payload,"inventory":{"revisions":["candidate"],"executions":[]},"revision":"candidate-restored"})
saved=snapshot(next_payload,"124")
assert saved["generation"]=="124-1" and saved["rollbackStarted"] and saved["fallbackProtected"] and saved["capture"]["recovery"]["watermarkStarted"]
assert saved["capture"]["recovery"]["watermarkRollbackAttempts"] == ["124-1"]
control("prepare",next_payload,succeeds=False)
print("Actual CLI passed partial migration, envelope binding, first unprotected refusal, protected rollback snapshot and watermark exposure")
