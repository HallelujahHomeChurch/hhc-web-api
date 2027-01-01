#!/usr/bin/env python3
"""Fence the bulletin bridge using the existing migration Job and exact deployment inventory."""
import base64
import hashlib
import secrets
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time
from bulletin_cutover_inventory import arm_rows, resource_path, runtime_release, template_images

TERMINAL = ("Succeeded", "Failed", "Stopped", "Canceled", "Cancelled")
ACTIVE = ("Running", "Processing", "Pending")
EXTRACTOR = "hhc-web-bulletin-extractor"
IMAGE = re.compile(r"^[a-zA-Z0-9./_-]+@sha256:[a-f0-9]{64}$")
NAME = re.compile(r"^[a-zA-Z0-9_-]+$")


def az(*args):
    result = subprocess.run(["az", *args, "--only-show-errors", "-o", "json"],
                            capture_output=True, text=True, timeout=45)
    if result.returncode:
        raise ValueError("bulletin cutover inventory or migration job command failed")
    return json.loads(result.stdout)


def execution_rows(job_path, query):
    return [{"name": row["name"], "status": row["properties"].get("status"),
                   "images": template_images(row["properties"])}
                  for row in arm_rows(job_path + "/executions", query)]


def inventory_rows(group, app, job, query):
    app_path = resource_path(group, "containerApps", app)
    job_path = resource_path(group, "jobs", job)
    revisions = [{"name": row["name"], "active": row["properties"].get("active"),
                  "images": template_images(row["properties"]), "release": runtime_release(row["properties"])}
                 for row in arm_rows(app_path + "/revisions", query)]
    if not revisions:
        raise ValueError("API revision inventory unavailable")
    cli_revisions=query("containerapp","revision","list","-g",group,"-n",app,"--all","--query","[].{name:name,active:properties.active}")
    arm_revisions={row["name"]:row["active"] for row in revisions}
    if not isinstance(cli_revisions,list) or not cli_revisions or any(not isinstance(row,dict) or type(row.get("active")) is not bool or arm_revisions.get(row.get("name"))!=row["active"] for row in cli_revisions):
        raise ValueError("independent API revision inventory differs")
    # Independently check the CLI's active identities against the paginated
    # ARM view, including a late execution visible only in the second listing.
    executions = execution_rows(job_path, query)
    cli = query("containerapp", "job", "execution", "list", "-g", group, "-n", job,
                "--query", "[].{name:name,status:properties.status}")
    if not isinstance(cli,list) or any(not isinstance(row,dict) or not isinstance(row.get("name"),str) or row.get("status") not in TERMINAL+ACTIVE for row in cli):
        raise ValueError("independent bulletin execution inventory unavailable")
    running = {row["name"] for row in cli if row["status"] in ACTIVE}
    observed = {row["name"] for row in executions if row["status"] in ACTIVE}
    if not running <= observed:
        # A queue wake can start between the paginated ARM read and the CLI read.
        # Require every active identity from either view in the newer complete scan.
        if any(row["status"] not in ACTIVE + TERMINAL for row in executions):
            raise ValueError("unknown predecessor execution state")
        executions = execution_rows(job_path, query)
        if not (running | observed) <= {row["name"] for row in executions}:
            raise ValueError("active extractor execution absent from complete ARM inventory")
    return revisions, executions


def replica_counts(app_path, revisions, query):
    # Check all retained revisions within the three-minute proof window.
    def count(name):
        return name, len(arm_rows(f"{app_path}/revisions/{name}/replicas", query))

    with ThreadPoolExecutor(max_workers=6) as pool:
        return dict(pool.map(count, revisions))


def expected_inventory(group, app, job, query=az):
    revisions, executions = inventory_rows(group, app, job, query)
    if any(e.get("status") not in TERMINAL + ACTIVE for e in executions):
        raise ValueError("unknown predecessor execution state")
    names = [e["name"] for e in executions if e["status"] in ACTIVE]
    terminal = [e["name"] for e in executions if e["status"] in TERMINAL]
    app_path=resource_path(group,"containerApps",app)
    counts = replica_counts(app_path, [r["name"] for r in revisions if r["active"] is False], query)
    retired = [name for name, count in counts.items() if count == 0]
    return {"revisions": [r["name"] for r in revisions], "executions": names,"terminalExecutions":terminal,"retiredRevisions":retired}


def inventory(group, app, job, api_image, extractor_image, generation, wake="", rollback=False, query=az,
              expected_revision="", release="", legacy_snapshot=None):
    started = datetime.now(timezone.utc).isoformat()
    if not expected_revision or not NAME.fullmatch(expected_revision):
        raise ValueError("expected bulletin revision unavailable")
    def app_state():
        return query("containerapp", "show", "-g", group, "-n", app,
                     "--query", "{ready:properties.latestReadyRevisionName,latest:properties.latestRevisionName}")
    if app_state() != {"ready": expected_revision, "latest": expected_revision}:
        raise ValueError("expected API revision is not ready")
    def job_state():
        return query("containerapp", "job", "show", "-g", group, "-n", job,
                     "--query", "{images:properties.template.containers[].image,trigger:properties.configuration.triggerType,event:properties.configuration.eventTriggerConfig,schedule:properties.configuration.scheduleTriggerConfig,release:properties.template.containers[0].env[?name=='RELEASE'].value | [0]}")
    config = job_state()
    if not isinstance(config, dict) or config.get("images") != [extractor_image] or (release and config.get("release") != release):
        raise ValueError("extractor template or writer release differs")
    trigger = config.get("trigger")
    event = config.get("event")
    scale = event.get("scale") if isinstance(event, dict) else None
    rules = scale.get("rules") if isinstance(scale, dict) else None
    max_exec, parallelism, queue, cron = 0, 0, "", ""
    if trigger == "Event" and isinstance(rules, list) and len(rules) == 1 and rules[0].get("type") == "azure-queue" and rules[0].get("metadata", {}).get("queueName") == "bulletin-extraction" and scale.get("maxExecutions") == 1 and event.get("parallelism") == 1:
        max_exec, parallelism, queue = 1, 1, "bulletin-extraction"
    else:
        raise ValueError("extractor Event trigger is not enabled for the bulletin queue")
    revisions, executions = inventory_rows(group, app, job, query)
    proof_revisions = []
    app_path = resource_path(group, "containerApps", app)
    counts = replica_counts(app_path, [r["name"] for r in revisions], query)
    for revision in revisions:
        if (type(revision.get("active")) is not bool
                or not isinstance(revision.get("images"), list) or len(revision["images"]) != 1
                or not revision["images"][0]):
            raise ValueError("API revision evidence incomplete")
        replicas = counts[revision["name"]]
        current = revision["name"] == expected_revision
        if current:
            if not revision["active"] or revision["images"] != [api_image] or not replicas or (release and revision.get("release") != release):
                raise ValueError("expected API revision is not serving")
        elif revision["active"] or replicas:
            raise ValueError("another API revision can still execute bulletin work")
        proof_revisions.append({"name": revision["name"], "active": revision["active"],
                                "image": revision["images"][0], "replicas": replicas})
    if sum(r["name"] == expected_revision for r in proof_revisions) != 1:
        raise ValueError("expected API revision absent or duplicated")
    # Repeat the complete execution/revision enumeration after checking replicas.
    # A late execution from the old template is evidence to refuse, even on a later page.
    latest_revisions, latest_executions = inventory_rows(group, app, job, query)
    first_by_name={row["name"]:row for row in revisions}
    second_by_name={row["name"]:row for row in latest_revisions}
    proven_retired={row["name"] for row in proof_revisions if row["active"] is False and row["replicas"]==0}
    if any(first_by_name.get(name)!=row for name,row in second_by_name.items()) or not (first_by_name.keys()-second_by_name.keys())<=proven_retired or app_state() != {"ready": expected_revision, "latest": expected_revision} or job_state() != config:
        raise ValueError("bulletin deployment changed during inventory")
    latest_by_name = {row["name"]: row for row in latest_executions}
    for row in executions:
        if row["status"] in TERMINAL:
            continue
        current=latest_by_name.get(row["name"])
        if row["status"] not in ACTIVE or not current or (row["images"] != [extractor_image] and current["status"] not in TERMINAL):
            raise ValueError("previous live execution exit is unverified")
    proof_executions = []
    for execution in latest_executions:
        status = execution.get("status")
        images = execution.get("images")
        if status in TERMINAL:
            image = images[0] if isinstance(images, list) and len(images) == 1 else ""
        elif status in ACTIVE and images == [extractor_image]:
            image = extractor_image
        else:
            raise ValueError("an incompatible extractor execution may still run")
        proof_executions.append({"name": execution["name"], "image": image, "status": status})
    if not proof_executions or not rollback and not any(
            e["name"] == wake and e["status"] == "Succeeded" and e["image"] == extractor_image for e in proof_executions):
        raise ValueError("missing positive extractor execution evidence")
    return {"api": api_image, "extractor": extractor_image, "revision": expected_revision,
            "apiRevisions": proof_revisions, "executions": proof_executions, "generation": generation,
            "startedAt": started, "observedAt": datetime.now(timezone.utc).isoformat(),
            "triggerType": trigger, "maxExecutions": max_exec, "parallelism": parallelism, "queue": queue,
            "scheduleCron": cron, "runtimeRelease": release,
            "wakeExecution": wake, "rollbackVerified": rollback}


def run_control(group, job, image, action, payload, query=az, snooze=time.sleep, logs=None):
    template = query("containerapp", "job", "show", "-g", group, "-n", job,
                     "--query", "{containers:[properties.template.containers[0].{name:name,image:image,command:command,env:env,resources:resources}]}")
    if not isinstance(template, dict) or not isinstance(template.get("containers"), list) or len(template["containers"]) != 1:
        raise ValueError("migration job template unavailable")
    container = template["containers"][0]
    if container.get("command") != ["/hhc-web-migrate"] or not IMAGE.fullmatch(image):
        raise ValueError("migration job is not the verified candidate")
    if container.get("image") != image:
        if action!="snapshot":
            raise ValueError("migration job is not the verified candidate")
        # The read-only candidate command may inspect the gate before the
        # migration Job itself is changed by deployment.
        container["image"]=image
    resources = container.get("resources")
    if not isinstance(resources, dict) or "cpu" not in resources or "memory" not in resources:
        raise ValueError("migration job resource evidence unavailable")
    container["resources"] = {key: resources[key] for key in ("cpu", "memory")}
    raw = json.dumps({**payload, "controlNonce": secrets.token_hex(16)}, separators=(",", ":"))
    container["args"] = ["--bulletin-cutover", action, "--bulletin-cutover-input", raw]
    with tempfile.NamedTemporaryFile(mode="w", suffix=".yaml") as config:
        json.dump(template, config)
        config.flush()
        execution = query("containerapp", "job", "start", "-g", group, "-n", job, "--yaml", config.name,
                          "--query", "name")
    if not isinstance(execution, str) or not execution.startswith(job + "-"):
        raise ValueError("migration job execution identity unavailable")
    for _ in range(60):
        state = query("containerapp", "job", "execution", "show", "-g", group, "-n", job,
                      "--job-execution-name", execution, "--query", "properties.status")
        if state == "Succeeded":
            receipt = f"BULLETIN_CUTOVER_CONTROL {action} {hashlib.sha256(raw.encode()).hexdigest()}"
            output = (logs or read_execution_logs)(group, job, execution)
            receipts = re.findall(r"BULLETIN_CUTOVER_CONTROL [a-z-]+ [0-9a-f]{64}", output)
            if receipts != [receipt]:
                raise ValueError("migration job did not attest the requested bulletin control")
            return execution
        if state in TERMINAL or state == "Degraded":
            raise ValueError("bulletin cutover control refused the transition")
        snooze(5)
    raise ValueError("bulletin cutover control completion unverified")


def read_execution_logs(group, job, execution):
    result = subprocess.run(["az", "containerapp", "job", "logs", "show", "-g", group, "-n", job,
                             "--execution", execution, "--container", "hhc-web-migrate", "--tail", "200",
                             "--only-show-errors"], capture_output=True, text=True, timeout=45)
    if result.returncode:
        raise ValueError("original bulletin snapshot receipt unavailable")
    return result.stdout

def read_snapshot_logs(group, job, execution):
    return parse_snapshot_logs(read_execution_logs(group,job,execution))


def parse_snapshot_logs(logs):
    chunks = {}
    total = None
    for line in logs.splitlines():
        match = re.search(r"BULLETIN_CUTOVER_SNAPSHOT (\d+)/(\d+) ([A-Za-z0-9+/=]+)", line)
        if match is None:
            continue
        index, count = int(match[1]), int(match[2])
        if total is not None and total != count or index in chunks or not 1 <= index <= count <= 100:
            raise ValueError("ambiguous bulletin snapshot receipt")
        total = count
        chunks[index] = match[3]
    if not total or len(chunks) != total:
        raise ValueError("incomplete bulletin snapshot receipt")
    return json.loads(base64.b64decode("".join(chunks[i] for i in range(1, total + 1)), validate=True))


RECOVERY_SETTINGS = (
    "CMS_LOCATIONS_ENABLED", "CMS_LOCATIONS_VERSION", "CMS_LOCATIONS_PREVIOUS_ENABLED", "CMS_LOCATIONS_PREVIOUS_VERSION",
    "CMS_PRIVATE_SERVICE_VERSIONS", "CMS_PRIVATE_SERVICE_PREVIOUS_VERSIONS", "CMS_DAPR_ENABLED", "CMS_DAPR_PREVIOUS_ENABLED",
    "PREVIOUS_WORKER_REVISION", "PREVIOUS_WORKER_IMAGE_REF", "PREVIOUS_WATERMARK_JOB_IMAGE_REF", "PREVIOUS_WATERMARK_JOB_RELEASE",
    "BULLETIN_WORKER_IDENTITY_ENABLED", "BULLETIN_WORKER_ASSET_AUTH", "BULLETIN_WATERMARK_PRIVACY_VERSION",
    "RUNTIME_CPU", "RUNTIME_MEMORY", "BULLETIN_EXTRACTOR_ASSET_AUDIENCE", "PDF_ROUTE_CHANGED",
)


def recovery_settings():
    return {key: os.environ.get(key, "") for key in RECOVERY_SETTINGS}


def write_env(env_file, settings):
    if any(not isinstance(v,str) or "\n" in v or "\r" in v for v in settings.values()):
        raise ValueError("invalid bulletin recovery environment data")
    with open(env_file,"a") as file:
        for key,value in settings.items():
            file.write(f"{key}={value}\n")


def restore_predecessor(saved, generation, runner_temp, env_file):
    if not saved.get("generation"):
        return
    if (not saved["generation"].startswith(generation + "-") and not saved.get("takeoverAllowed")) or not NAME.fullmatch(saved["generation"]):
        raise ValueError("bulletin snapshot generation differs")
    release, capture = saved["release"], saved["capture"]
    marker=release.get("runtimeRelease","")
    if not IMAGE.fullmatch(release["api"]) or not IMAGE.fullmatch(release["extractor"]) or not NAME.fullmatch(capture["revision"]) or marker and not re.fullmatch(r"[0-9a-f]{40}",marker):
        raise ValueError("invalid bulletin predecessor receipt")
    recovery = capture.get("recovery")
    if not isinstance(recovery,dict) or set(recovery.get("settings",{})) != set(RECOVERY_SETTINGS):
        raise ValueError("original CMS and watermark recovery settings unavailable")
    if saved.get("rollbackStarted") and not saved.get("fallbackProtected"):
        raise ValueError("unprotected predecessor rollback cannot resume automatically")
    settings=recovery["settings"]
    if any(not isinstance(v,str) or "\n" in v or "\r" in v for v in settings.values()):
        raise ValueError("invalid original recovery settings")
    target = Path(runner_temp) / "extractor-rollback.json"
    # Use restrictive file permissions and keep private references off stdout.
    fd = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w") as file:
        os.fchmod(file.fileno(), 0o600)
        json.dump(capture["snapshot"], file)
    saved_file=Path(runner_temp)/"bulletin-predecessor.json"
    with open(saved_file,"w",opener=lambda path,flags:os.open(path,flags,0o600)) as file:
        os.fchmod(file.fileno(),0o600)
        json.dump(saved,file)
    write_env(env_file,settings)
    with open(env_file, "a") as file:
        for key, value in (
            ("PREVIOUS_READY_REVISION", capture["revision"]), ("PREVIOUS_IMAGE_REF", release["api"]),
            ("PREVIOUS_EXTRACTOR_IMAGE_REF", release["extractor"]), ("PREVIOUS_EXTRACTOR_SNAPSHOT", str(target)),
            ("BULLETIN_PREDECESSOR_RESTORED", "1"),
            ("BULLETIN_CUTOVER_GENERATION", "" if saved.get("takeoverAllowed") else saved["generation"]),
            ("BULLETIN_TAKEOVER_FROM", saved["generation"] if saved.get("takeoverAllowed") else ""),
            ("BULLETIN_PREDECESSOR_RECEIPT", str(saved_file)),
            ("BULLETIN_CAPTURED_CANDIDATE_REVISION", capture["candidateRevision"]),
            ("BULLETIN_ROLLBACK_PENDING", "1" if saved.get("rollbackStarted") else "0"),
            ("BULLETIN_RECOVERY_REQUIRED", "1" if saved.get("fallbackProtected") and not saved.get("takeoverAllowed") else "0"),
            ("BULLETIN_WATERMARK_MAY_HAVE_CHANGED", "1" if recovery.get("watermarkStarted") else "0"),
            ("BULLETIN_PREVIOUS_RUNTIME_RELEASE", release.get("runtimeRelease", "")),
        ):
            file.write(f"{key}={value}\n")


def deployment_status(group, name):
    result = subprocess.run(["az", "deployment", "group", "show", "-g", group, "-n", name,
                             "--query", "properties.provisioningState", "-o", "json", "--only-show-errors"],
                            capture_output=True, text=True, timeout=45)
    if result.returncode:
        if "(DeploymentNotFound)" in result.stderr:
            return "Absent"
        raise ValueError("prior bulletin deployment status unavailable")
    return json.loads(result.stdout)


def verify_attempt_deployments(saved, group, app, status=deployment_status, current_attempt=""):
    capture = saved["capture"]
    suffixes = set(capture["recovery"].get("watermarkRollbackAttempts", []))
    for attempt in capture["attempts"]:
        prefix = app + "--bulletin-"
        revision = attempt["revision"]
        if not revision.startswith(prefix):
            raise ValueError("unrecognized prior bulletin deployment identity")
        suffixes.add(revision.removeprefix(prefix))
    for rollback_revision in [*capture.get("rollbackRevisions", []), capture.get("rollbackRevision", "")]:
        if rollback_revision and rollback_revision != capture["revision"]:
            prefix = app + "--rollback-"
            if not rollback_revision.startswith(prefix):
                raise ValueError("unrecognized bulletin rollback revision")
            suffixes.add(rollback_revision.removeprefix(prefix))
    if current_attempt:
        suffixes.add(current_attempt)
    if any(not re.fullmatch(r"[0-9]+-[0-9]+", suffix) for suffix in suffixes):
        raise ValueError("invalid prior bulletin deployment attempt")
    states = {}
    for suffix in sorted(suffixes):
        for workload in ("runtime", "extractor", "bulletin-worker", "bulletin-worker-rollback", "migrate"):
            value = status(group, f"hhc-web-{workload}-{suffix}")
            if value not in ("Succeeded", "Failed", "Canceled", "Cancelled", "Absent"):
                raise ValueError("prior bulletin deployment has not reached a terminal state")
            states[workload, suffix] = value
    return states


def verify_serving_identity(saved, group, app, query=az, rollback=False):
    capture, previous = saved["capture"], saved["release"]
    attempts = {a["revision"]: a["release"] for a in capture["attempts"]}
    if rollback:
        for revision in [*capture.get("rollbackRevisions", []), capture.get("rollbackRevision", "")]:
            if revision:
                attempts[revision] = previous
    state_args = ("containerapp", "show", "-g", group, "-n", app,
                  "--query", "{ready:properties.latestReadyRevisionName,latest:properties.latestRevisionName}")
    state = query(*state_args)
    observed = {}
    for key in ("ready", "latest"):
        revision = state[key]
        expected = previous if revision == capture["revision"] else attempts.get(revision)
        if not expected or not NAME.fullmatch(revision):
            raise ValueError("ready or latest revision is outside the persisted bulletin attempts")
        properties = query("containerapp", "revision", "show", "-g", group, "-n", app,
                           "--revision", revision, "--query", "properties")
        images = template_images(properties)
        marker = runtime_release(properties) or ""
        if images != [expected["api"]] or expected.get("runtimeRelease") and marker != expected["runtimeRelease"]:
            raise ValueError("ready or latest revision image or release differs from persisted identity")
        observed[key] = {"revision": revision, "image": images[0], "runtimeRelease": marker}
    if query(*state_args) != state:
        raise ValueError("CMS serving revision changed during preflight")
    return observed


def verify_serving(saved, group, app, query=az, verify=None, status=deployment_status):
    verify_attempt_deployments(saved, group, app, status)
    observed = verify_serving_identity(saved, group, app, query, rollback=saved.get("rollbackStarted", False))
    capture = saved["capture"]
    settings = capture["recovery"]["settings"]
    prior = ("CMS_LOCATIONS_ENABLED", "CMS_LOCATIONS_VERSION", "CMS_PRIVATE_SERVICE_VERSIONS", "CMS_DAPR_ENABLED")
    previous_values = dict(zip(prior, (settings[k] for k in
        ("CMS_LOCATIONS_PREVIOUS_ENABLED", "CMS_LOCATIONS_PREVIOUS_VERSION", "CMS_PRIVATE_SERVICE_PREVIOUS_VERSIONS", "CMS_DAPR_PREVIOUS_ENABLED"))))
    desired = {k: settings[k] for k in prior}
    state = {key: value["revision"] for key, value in observed.items()}
    previous_revisions = [capture["revision"], *capture.get("rollbackRevisions", []), capture.get("rollbackRevision")]
    ready_previous = state["ready"] in previous_revisions
    latest_previous = state["latest"] in previous_revisions
    if ready_previous != latest_previous:
        for key in prior:
            if key == "CMS_PRIVATE_SERVICE_VERSIONS":
                equivalent = json.loads(previous_values[key]) == json.loads(desired[key])
            else:
                equivalent = previous_values[key] == desired[key]
            if not equivalent:
                raise ValueError("mixed readiness crosses a CMS alias, pin or Dapr transition")
    env = {**os.environ, **(previous_values if ready_previous else desired)}
    if verify is None:
        def verify(args, env):
            subprocess.run(["bash", "scripts/cms-locations-release.sh", *args], env=env, check=True)
    args = ["verify", state["ready"]] if state["ready"] == state["latest"] else ["verify-serving", state["ready"], state["latest"]]
    verify(args, env)
    if verify_serving_identity(saved, group, app, query, rollback=saved.get("rollbackStarted", False)) != observed:
        raise ValueError("CMS serving revision changed during preflight")
    return observed


def verify_recovery_readback(saved, group, app, query=az, status=deployment_status, current_attempt="", opening=False):
    states = verify_attempt_deployments(saved, group, app, status, current_attempt)
    verify_serving_identity(saved, group, app, query, rollback=True)
    # Resource provisioning also fences direct PATCH and Job update operations
    # that do not create an ARM group deployment record.
    terminal = ("Succeeded",) if opening else ("Succeeded", "Failed", "Canceled", "Cancelled")
    resources = {}
    for kind, name, required in (("app", app, True), ("job", EXTRACTOR, True),
                                 ("app", "hhc-web-bulletin-worker", False),
                                 ("job", "hhc-web-bulletin-watermark", False)):
        command = ("containerapp",) if kind == "app" else ("containerapp", "job")
        items = query(*command, "list", "-g", group, "--query",
                      f"[?name=='{name}'].{{name:name,state:properties.provisioningState}}")
        if not isinstance(items, list) or len(items) > 1 or required and not items:
            raise ValueError("bulletin recovery resource inventory unavailable")
        if items and (items[0].get("name") != name or items[0].get("state") not in terminal):
            raise ValueError("bulletin resource provisioning is not terminal")
        resources[name] = bool(items)
    extractor = query("containerapp", "job", "show", "-g", group, "-n", EXTRACTOR, "--query", "properties")
    releases = [saved["release"], *(a["release"] for a in saved["capture"]["attempts"])]
    if not any(template_images(extractor) == [release["extractor"]] and
               (not release.get("runtimeRelease") or runtime_release(extractor) == release["runtimeRelease"])
               for release in releases):
        raise ValueError("extractor template is outside the persisted bulletin attempts")
    recovery = saved["capture"]["recovery"]
    watermark_job = "hhc-web-bulletin-watermark"
    watermark_identity = {"image": "", "runtimeRelease": ""}
    if resources[watermark_job]:
        watermark = query("containerapp", "job", "show", "-g", group, "-n", watermark_job, "--query", "properties")
        images, marker = template_images(watermark), runtime_release(watermark) or ""
        if not images or len(images) != 1 or not isinstance(images[0], str) or not IMAGE.fullmatch(images[0]):
            raise ValueError("watermark Job image evidence unavailable")
        image = images[0]
        owned = image == recovery["settings"]["PREVIOUS_WATERMARK_JOB_IMAGE_REF"] and marker == recovery["settings"]["PREVIOUS_WATERMARK_JOB_RELEASE"]
        for attempt in saved["capture"]["attempts"]:
            suffix = attempt["revision"].removeprefix(app + "--bulletin-")
            if owned or states.get(("bulletin-worker", suffix), "Absent") == "Absent" or marker != attempt["release"].get("runtimeRelease"):
                continue
            deployed = query("deployment", "group", "show", "-g", group, "-n", f"hhc-web-bulletin-worker-{suffix}",
                             "--query", "{image:properties.parameters.watermarkWorkerImage.value,release:properties.parameters.release.value,deployJob:properties.parameters.deployWatermarkJob.value}")
            owned = deployed == {"image": image, "release": marker, "deployJob": True}
            if owned and suffix == current_attempt and image != os.environ.get("WATERMARK_IMAGE_REF"):
                owned = False
        if not owned:
            raise ValueError("watermark Job image or release is outside the persisted deployment attempts")
        watermark_identity = {"image": image, "runtimeRelease": marker}
    if recovery.get("watermarkRecoveryIdentity") is not None and recovery["watermarkRecoveryIdentity"] != watermark_identity:
        raise ValueError("watermark Job identity differs from the persisted first recovery read")
    exposed = any(workload == "bulletin-worker" and value != "Absent"
                  for (workload, _), value in states.items())
    if recovery.get("watermarkStarted", False) and not exposed and not recovery.get("watermarkRollbackAttempts") and recovery.get("watermarkRecoveryIdentity") is None:
        # The exposure marker precedes submission. If deployment history is
        # absent, require the exact original watermark resources before skipping
        # recovery; a missing or changed resource is insufficient evidence.
        settings = recovery["settings"]
        worker, watermark_job = "hhc-web-bulletin-worker", "hhc-web-bulletin-watermark"
        if resources[worker] != bool(settings["PREVIOUS_WORKER_IMAGE_REF"]) or resources[watermark_job] != bool(settings["PREVIOUS_WATERMARK_JOB_IMAGE_REF"]):
            raise ValueError("watermark deployment disappeared without original resource evidence")
        if resources[worker]:
            app_state = query("containerapp", "show", "-g", group, "-n", worker,
                              "--query", "{ready:properties.latestReadyRevisionName,latest:properties.latestRevisionName,images:properties.template.containers[].image}")
            revision = settings["PREVIOUS_WORKER_REVISION"]
            if app_state != {"ready": revision, "latest": revision, "images": [settings["PREVIOUS_WORKER_IMAGE_REF"]]}:
                raise ValueError("original watermark App identity differs")
        if resources[watermark_job]:
            watermark = query("containerapp", "job", "show", "-g", group, "-n", watermark_job, "--query", "properties")
            if template_images(watermark) != [settings["PREVIOUS_WATERMARK_JOB_IMAGE_REF"]] or runtime_release(watermark) != settings["PREVIOUS_WATERMARK_JOB_RELEASE"]:
                raise ValueError("original watermark Job image differs")
            if not resources[worker] and (watermark.get("configuration", {}).get("triggerType") != "Event" or
                    watermark.get("configuration", {}).get("eventTriggerConfig", {}).get("scale", {}).get("maxExecutions") != 20):
                raise ValueError("original watermark Job admission differs")
    return recovery.get("watermarkStarted", False) and (exposed or bool(recovery.get("watermarkRollbackAttempts")) or recovery.get("watermarkRecoveryIdentity") is not None), watermark_identity


def pending_receipt(group, job, api, payload, run_id, revision):
    execution = run_control(group, job, api, "snapshot", {**payload, "generation": run_id})
    saved = read_snapshot_logs(group, job, execution)
    pending = saved.get("pending", {})
    if (saved.get("generation") != payload["generation"] or saved.get("takeoverAllowed") or
            saved.get("capture", {}).get("candidateRevision") != revision or any(
                pending.get(key) != payload[key] for key in ("api", "extractor", "runtimeRelease"))):
        raise ValueError("no exact paused bulletin transition to recover or open")
    return saved


def save_receipt(saved, runner_temp, env_file):
    target = Path(runner_temp) / "bulletin-predecessor.json"
    with open(target, "w", opener=lambda path, flags: os.open(path, flags, 0o600)) as file:
        os.fchmod(file.fileno(), 0o600)
        json.dump(saved, file)
    write_env(env_file, {"BULLETIN_PREDECESSOR_RECEIPT": str(target)})


def main():
    action = sys.argv[1]
    if action not in ("prepare", "check-rollback", "activate", "rollback", "snapshot", "snapshot-if-current", "mark-watermark","verify-candidate","verify-serving","preflight-recovery","authorize-watermark-rollback","confirm-watermark-forward"):
        raise ValueError("unknown bulletin cutover action")
    group = os.environ["RESOURCE_GROUP"]
    app = os.environ["API_APP_NAME"]
    job = os.environ["MIGRATION_JOB_NAME"]
    api, extractor = os.environ["IMAGE_REF"], os.environ["EXTRACTOR_IMAGE_REF"]
    run_id = os.environ["GITHUB_RUN_ID"]
    generation = os.environ.get("BULLETIN_CUTOVER_GENERATION") or run_id + "-" + os.environ["GITHUB_RUN_ATTEMPT"]
    payload = {"api": api, "extractor": extractor, "generation": generation, "runtimeRelease": os.environ["GITHUB_SHA"]}
    if action in ("snapshot","snapshot-if-current"):
        payload["generation"] = run_id
        execution = run_control(group, job, api, "snapshot", payload)
        saved = read_snapshot_logs(group, job, execution)
        restore_predecessor(saved, run_id, os.environ["RUNNER_TEMP"], os.environ["GITHUB_ENV"])
        write_env(os.environ["GITHUB_ENV"],{"BULLETIN_SNAPSHOT_CHECKED":"1"})
        print("Original bulletin predecessor restored" if saved.get("generation") else "No pending bulletin predecessor")
        return
    if action == "verify-serving":
        with open(os.environ["BULLETIN_PREDECESSOR_RECEIPT"]) as file:
            saved = json.load(file)
        observed = verify_serving(saved, group, app)
        with open(Path(os.environ["RUNNER_TEMP"]) / "bulletin-observed.json", "w") as file:
            json.dump(observed, file)
        write_env(os.environ["GITHUB_ENV"], {
            "BULLETIN_RETAINED_REVISION": observed["ready"]["revision"],
            "BULLETIN_RETAINED_IMAGE_REF": observed["ready"]["image"],
            "BULLETIN_RETAINED_LATEST": observed["latest"]["revision"],
        })
        return
    current_attempt = run_id + "-" + os.environ["GITHUB_RUN_ATTEMPT"]
    if action in ("preflight-recovery", "authorize-watermark-rollback", "check-rollback", "activate", "rollback"):
        revision = f"{app}--bulletin-{current_attempt}"
        if os.environ.get("BULLETIN_RECOVERY_REQUIRED") == "1":
            # An explicit recovery resume belongs to the captured attempt, not this rerun's suffix.
            revision = os.environ.get("BULLETIN_CAPTURED_CANDIDATE_REVISION", "")
            if (os.environ.get("BULLETIN_PREDECESSOR_RESTORED") != "1" or
                    not os.environ.get("BULLETIN_CUTOVER_GENERATION") or not NAME.fullmatch(revision)):
                raise ValueError("captured bulletin recovery attempt unavailable")
        saved = pending_receipt(group, job, api, payload, run_id, revision)
        if action == "preflight-recovery":
            def recovery_started(receipt):
                return any(a["generation"] == payload["generation"] and a["revision"] == revision and a.get("recoveryStarted") is True for a in receipt["capture"]["attempts"])
            if not recovery_started(saved):
                run_control(group, job, api, "record-bulletin-recovery", {**payload,"revision":revision})
                saved = pending_receipt(group, job, api, payload, run_id, revision)
                if saved["capture"]["candidateRevision"] != revision or not recovery_started(saved):
                    raise ValueError("durable bulletin recovery start unavailable")
        if (saved["capture"]["recovery"]["settings"] != recovery_settings() or
                saved["release"]["api"] != os.environ.get("PREVIOUS_IMAGE_REF") or
                saved["release"]["extractor"] != os.environ.get("PREVIOUS_EXTRACTOR_IMAGE_REF")):
            raise ValueError("recovery inputs differ from the persisted original snapshot")
        watermark_needed, watermark_identity = verify_recovery_readback(saved, group, app, current_attempt=current_attempt)
        if action == "preflight-recovery":
            if os.environ.get("BULLETIN_RUNTIME_RECOVERY_RESULT") not in ("0", "10", ""):
                raise ValueError("runtime recovery classification is unverified")
            if watermark_needed and saved["capture"]["recovery"].get("watermarkRecoveryIdentity") is None:
                run_control(group, job, api, "pin-watermark-recovery", {**payload, "revision": saved["capture"]["candidateRevision"], "watermarkJobIdentity": watermark_identity})
                saved = pending_receipt(group, job, api, payload, run_id, revision)
                if saved["capture"]["recovery"].get("watermarkRecoveryIdentity") != watermark_identity:
                    raise ValueError("durable watermark recovery identity unavailable")
            save_receipt(saved, os.environ["RUNNER_TEMP"], os.environ["GITHUB_ENV"])
            write_env(os.environ["GITHUB_ENV"], {
                "BULLETIN_RUNTIME_RECOVERY_RESULT": os.environ["BULLETIN_RUNTIME_RECOVERY_RESULT"],
                "BULLETIN_WATERMARK_RECOVERY_NEEDED": "1" if watermark_needed else "0",
                "BULLETIN_WATERMARK_MAY_HAVE_CHANGED": "1" if saved["capture"]["recovery"].get("watermarkStarted") else "0",
            })
            print("Exact paused bulletin transition and terminal ARM operations verified")
            return
        if action == "authorize-watermark-rollback":
            if not watermark_needed or saved["capture"]["recovery"].get("watermarkRecoveryIdentity") != watermark_identity:
                raise ValueError("watermark recovery exposure or first identity has not been proven")
            payload["revision"] = current_attempt
            payload["capture"] = {"candidateRevision": saved["capture"]["candidateRevision"]}
            payload["watermarkJobIdentity"] = watermark_identity
            run_control(group, job, api, action, payload)
            authorized_capture = pending_receipt(group, job, api, payload, run_id, revision)["capture"]
            authorized = authorized_capture["recovery"].get("watermarkRollbackAttempts", [])
            if current_attempt not in authorized or authorized_capture["candidateRevision"] != payload["capture"]["candidateRevision"] or authorized_capture["recovery"].get("watermarkRecoveryIdentity") != watermark_identity:
                raise ValueError("durable watermark rollback authorization unavailable")
            write_env(os.environ["GITHUB_ENV"], {"BULLETIN_WATERMARK_ROLLBACK_ATTEMPTS": json.dumps(authorized, separators=(",", ":")),
                                                            "BULLETIN_WATERMARK_JOB_IDENTITY": json.dumps([watermark_identity["image"], watermark_identity["runtimeRelease"]] if watermark_identity["image"] else [], separators=(",", ":"))})
            return
    previous_api, previous_extractor = os.environ["PREVIOUS_IMAGE_REF"], os.environ["PREVIOUS_EXTRACTOR_IMAGE_REF"]
    payload.update(previousAPI=previous_api, previousExtractor=previous_extractor)
    if action == "prepare":
        with open(os.environ["PREVIOUS_EXTRACTOR_SNAPSHOT"]) as file:
            raw = json.load(file)
        snapshot = {"id": raw["id"], "identity": raw["identity"],
                    "properties": {key: raw["properties"][key] for key in ("configuration", "template")}}
        candidate = f"{app}--bulletin-{run_id}-{os.environ['GITHUB_RUN_ATTEMPT']}"
        if os.environ.get("BULLETIN_PREDECESSOR_RESTORED") == "1":
            prior_release = os.environ.get("BULLETIN_PREVIOUS_RUNTIME_RELEASE", "")
        else:
            prior_api_template = az("containerapp", "revision", "show", "-g", group, "-n", app,
                                    "--revision", os.environ["PREVIOUS_READY_REVISION"], "--query", "properties")
            prior_release = runtime_release(prior_api_template)
            if not prior_release or prior_release != runtime_release(snapshot["properties"]) or not re.fullmatch(r"[0-9a-f]{40}", prior_release):
                prior_release = ""
        payload["previousRuntimeRelease"] = prior_release
        with open(os.environ["GITHUB_ENV"], "a") as file:
            file.write(f"BULLETIN_PREVIOUS_RUNTIME_RELEASE={prior_release}\n")
        payload["capture"] = {"revision": os.environ["PREVIOUS_READY_REVISION"], "candidateRevision": candidate,
                              "inventory": expected_inventory(group, app, EXTRACTOR), "snapshot": snapshot,
                              "recovery":{"settings":recovery_settings(),"watermarkStarted":False}}
        if os.environ.get("BULLETIN_PREDECESSOR_RESTORED")=="1":
            with open(Path(os.environ["RUNNER_TEMP"])/"bulletin-observed.json") as file:
                payload["capture"]["observed"]=json.load(file)
            payload["capture"]["takeoverFrom"]=os.environ.get("BULLETIN_TAKEOVER_FROM","")
            with open(os.environ["BULLETIN_PREDECESSOR_RECEIPT"]) as file:
                saved=json.load(file)
            # Previously proven retired revisions may have aged out of ARM.
            known = saved["capture"]["inventory"].get("retiredRevisions", [])
            for name in known:
                if name not in payload["capture"]["inventory"]["revisions"]:
                    payload["capture"]["inventory"]["revisions"].append(name)
    elif action in ("verify-candidate", "confirm-watermark-forward"):
        payload["revision"]=os.environ["CANDIDATE_REVISION"]
    elif action == "mark-watermark":
        payload["revision"] = os.environ["CANDIDATE_REVISION"]
        run_control(group,job,api,action,payload)
        write_env(os.environ["GITHUB_ENV"],{"BULLETIN_WATERMARK_MAY_HAVE_CHANGED":"1"})
        print("Watermark deployment exposure recorded")
        return
    elif action == "check-rollback":
        payload["inventory"] = expected_inventory(group, app, EXTRACTOR)
        payload["revision"] = os.environ["BULLETIN_ROLLBACK_REVISION"]
    else:
        rollback = action == "rollback"
        if rollback and os.environ.get("BULLETIN_ROLLBACK_VERIFIED") != "true":
            raise ValueError("rollback restore and smoke have not succeeded")
        expected = (previous_api, previous_extractor) if rollback else (api, extractor)
        snapshot = None
        if rollback:
            with open(os.environ["PREVIOUS_EXTRACTOR_SNAPSHOT"]) as file:
                snapshot = json.load(file)
        payload["proof"] = inventory(group, app, EXTRACTOR, *expected, generation,
                                     wake=os.environ.get("BULLETIN_WAKE_EXECUTION", ""), rollback=rollback,
                                     expected_revision=os.environ["BULLETIN_ROLLBACK_REVISION" if rollback else "CANDIDATE_REVISION"],
                                     release=os.environ.get("BULLETIN_PREVIOUS_RUNTIME_RELEASE", "") if rollback else os.environ["GITHUB_SHA"],
                                     legacy_snapshot=snapshot)
    if action in ("activate", "rollback"):
        verify_recovery_readback(saved, group, app, current_attempt=current_attempt, opening=True)
    run_control(group, job, api, action, payload)
    if action == "prepare":
        capture = payload["capture"]
        prior = {"api": previous_api, "extractor": previous_extractor, "runtimeRelease": prior_release}
        attempts = saved["capture"]["attempts"] if os.environ.get("BULLETIN_PREDECESSOR_RESTORED") == "1" else []
        if not any(a["revision"] == candidate for a in attempts):
            attempts.append({"generation": generation, "revision": candidate,
                             "release": {"api": api, "extractor": extractor, "runtimeRelease": payload["runtimeRelease"]}})
        capture["attempts"] = attempts
        save_receipt({"release": prior, "capture": capture}, os.environ["RUNNER_TEMP"], os.environ["GITHUB_ENV"])
        write_env(os.environ["GITHUB_ENV"], {"BULLETIN_CUTOVER_GENERATION": generation})
    print(f"Bulletin cutover {action} confirmed")


if __name__ == "__main__":
    try:
        main()
    except (ValueError, KeyError, IndexError, AttributeError, subprocess.TimeoutExpired, subprocess.CalledProcessError) as error:
        print(str(error), file=sys.stderr)
        sys.exit(1)
