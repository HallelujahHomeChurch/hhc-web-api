#!/usr/bin/env python3
"""Pack and load the two scanned local runtime images by exact config identity."""
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys

from image_config_digest import archive_config_digest, image_config_digest

ROLES = {'api': 'hhc-web-api:verify', 'watermark': 'hhc-web-watermark:verify'}


def sha(path):
    with path.open('rb') as content:
        digest = hashlib.sha256()
        for block in iter(lambda: content.read(1024 * 1024), b''):
            digest.update(block)
        return digest.hexdigest()


def bundle(mode, directory, commit):
    assert re.fullmatch('[0-9a-f]{40}', commit)
    provenance = directory / 'provenance.json'
    if mode == 'pack':
        directory.mkdir()
        records = {}
        for role, ref in ROLES.items():
            path = directory / (role + '.tar')
            subprocess.run(['docker', 'save', '--output', path, ref], check=True)
            subprocess.run(['gzip', '-1', '-n', str(path)], check=True)
            path = path.with_suffix('.tar.gz')
            records[role] = {'archive': sha(path), 'config': archive_config_digest(path, ref)}
        provenance.write_text(json.dumps({'commit': commit, 'images': records}))
    else:
        assert mode == 'load' and {p.name for p in directory.iterdir()} == {'provenance.json', 'api.tar.gz', 'watermark.tar.gz'}
        assert all(p.is_file() and not p.is_symlink() for p in directory.iterdir())
        evidence = json.loads(provenance.read_text())
        assert evidence['commit'] == commit and set(evidence['images']) == set(ROLES)
        for role, ref in ROLES.items():
            path = directory / (role + '.tar.gz')
            record = evidence['images'][role]
            assert sha(path) == record['archive'] and archive_config_digest(path, ref) == record['config']
            subprocess.run(['docker', 'load', '--input', path], check=True)
            assert image_config_digest(ref) == record['config']
        with open(os.environ['GITHUB_OUTPUT'], 'a') as out:
            for role, record in evidence['images'].items():
                out.write(f"{role}_config={record['config']}\n")


if __name__ == '__main__':
    bundle(sys.argv[1], Path(sys.argv[2]), sys.argv[3])
