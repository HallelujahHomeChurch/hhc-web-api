#!/usr/bin/env python3
"""Run the release shell steps with simulated Azure and CMS capture."""
import test_no_cloud
import json
import os
import re
import subprocess
import sys
import tempfile
import textwrap
from pathlib import Path

workflow = Path(sys.argv[1] if len(sys.argv) > 1 else ".github/workflows/release.yml").read_text()
deploy = workflow.split("  deploy:\n", 1)[1].split("  public_acceptance:\n", 1)[0]
steps = dict((block.splitlines()[0], block) for block in deploy.split("      - name: ")[1:])


def shell(name):
    block = steps[name]
    if "\n        run: |\n" in block:
        return textwrap.dedent(block.split("\n        run: |\n", 1)[1])
    return re.search(r"^        run: (.+)$", block, re.M)[1]


pins = {
    "CMS_LOCATIONS_ENABLED": "true",
    "CMS_LOCATIONS_VERSION": "a"*32,
    "CMS_PRIVATE_SERVICE_VERSIONS": json.dumps({"account": "b"*32}, separators=(",", ":")),
    "CMS_DAPR_ENABLED": "false",
}
names = {
    "CMS_LOCATIONS_ENABLED": "enableGatewayLocationsAlias",
    "CMS_LOCATIONS_VERSION": "gatewayLocationsSecretVersion",
    "CMS_PRIVATE_SERVICE_VERSIONS": "cmsPrivateServiceVersions",
    "CMS_DAPR_ENABLED": "cmsDaprEnabled",
}
expected = {name: pins[key] for key, name in names.items()}
for restored in (False, True):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        (root/"scripts").mkdir()
        az = root/"az"
        az.write_text("#!/usr/bin/env python3\nimport json, os, sys\n"
                      "args=sys.argv[1:]\n"
                      "with open(os.environ['COMMAND_LOG'],'a') as f: f.write(json.dumps(args)+'\\n')\n"
                      "print('{}')\n")
        az.chmod(0o700)
        checker = root/"scripts/check-what-if.sh"
        checker.write_text("#!/bin/bash\nexit 0\n")
        checker.chmod(0o700)
        capture = root/"scripts/cms-locations-release.sh"
        capture.write_text("#!/bin/bash\n" + "".join(
            "printf '%s\\n' '" + key+"="+value+"' >> \"$GITHUB_ENV\"\n"
            for key,value in pins.items()))
        capture.chmod(0o700)
        env = {**os.environ, "PATH":str(root)+os.pathsep+os.environ["PATH"],
               "COMMAND_LOG":str(root/"log"), "GITHUB_ENV":str(root/"env"),
               "RUNNER_TEMP":str(root), "GITHUB_RUN_ID":"123", "GITHUB_RUN_ATTEMPT":"2" if restored else "1",
               "API_APP_NAME":"hhc-web-api", "PREVIOUS_READY_REVISION":"old"}
        for key in pins:
            env.pop(key, None)
        if restored:
            env.update(pins)
        for name in steps:
            if name not in ("Capture CMS locations alias release state","Reject destructive infrastructure changes","Deploy API"):
                continue
            if restored and name == "Capture CMS locations alias release state":
                continue
            subprocess.run(["bash","-e","-c",shell(name)],cwd=root,env=env,check=True)
            env_path=root/"env"
            if env_path.exists():
                env.update(line.split("=",1) for line in env_path.read_text().splitlines())
                env_path.unlink()
        values = []
        for line in (root/"log").read_text().splitlines():
            args=json.loads(line)
            values.append(dict(arg.split("=",1) for arg in args if "=" in arg and arg.split("=",1)[0] in expected))
        assert len(values) == 2 and values[0] == values[1] == expected, (restored, values)
print("Actual workflow shell: first introduction and saved-snapshot what-if inputs match deployment")
