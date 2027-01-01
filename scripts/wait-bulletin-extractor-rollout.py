#!/usr/bin/env python3
"""Drain old Event Job executions before enabling the new API producer."""
import json
import os
import re
import subprocess
import time
from deployment_config import valid_image
from bulletin_cutover_inventory import arm_rows, resource_path, template_images

TERMINAL = {'Succeeded', 'Failed', 'Stopped', 'Canceled', 'Cancelled'}


def drained(executions, image):
    if not isinstance(executions, list):
        raise ValueError('Execution inventory unavailable')
    for execution in executions:
        if not isinstance(execution, dict) or not isinstance(execution.get('status'), str):
            raise ValueError('Execution status unavailable')
        if execution['status'] not in TERMINAL and execution.get('images') != [image]:
            return False
    return True


def main():
    image = os.environ['EXTRACTOR_IMAGE_REF']
    if not valid_image(image, 'extractor'):
        raise ValueError('Pinned extractor image required')
    for attempt in range(60):
        def query(*args):
            result = subprocess.run(["az", *args, "--only-show-errors", "-o", "json"], capture_output=True, text=True, timeout=30)
            if result.returncode:
                raise ValueError("Execution inventory unavailable")
            return json.loads(result.stdout)
        path = resource_path(os.environ["RESOURCE_GROUP"], "jobs", "hhc-web-bulletin-extractor")
        executions = [{"status": row["properties"].get("status"), "images": template_images(row["properties"])}
                      for row in arm_rows(path + "/executions", query)]
        if drained(executions, image):
            print('Compatible extractor deployed; old executions drained')
            return
        if attempt < 59:
            time.sleep(5)
    raise ValueError('Old extractor executions still active; producer remains unchanged')


if __name__ == '__main__':
    main()
