#!/usr/bin/env python3
"""Read the exact full native plan and receipts admitted from CI."""
import json
import os
from pathlib import Path
import re
import sys
from extractor_selection import aggregate, load


def proof(directory, tested, run, attempt):
    assert re.fullmatch('[0-9a-f]{40}', tested) and re.fullmatch('[1-9][0-9]*', run) and re.fullmatch('[1-9][0-9]*', attempt)
    plan = load(directory / 'release.json', 'release', tested)
    assert all(entry['tier'] == 'full' for entry in plan['entries'])
    receipts = [json.loads(path.read_text()) for path in (directory / 'receipts').glob('*.json')]
    aggregate(plan, receipts, run, attempt)
    publication = json.loads((directory / 'publication.json').read_text())
    pin = json.loads(Path('scripts/extractor-producer.json').read_text())
    assert publication['renderer'] == pin['image'] == os.environ.get('BULLETIN_RENDERER_IMAGE', pin['image'])
    assert re.fullmatch('[0-9a-f]{64}', publication['archive'])
    return plan, receipts, publication


if __name__ == '__main__':
    plan, _, publication = proof(Path(sys.argv[1]), *sys.argv[2:5])
    with open(os.environ['GITHUB_OUTPUT'], 'a') as out:
        out.write(f"config_id={plan['image']}\narchive_sha={publication['archive']}\n")
