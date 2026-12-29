#!/usr/bin/env python3
"""Exercise release admission without GitHub, registry, or cloud credentials."""
import importlib.util
import json
import os
import tempfile
from pathlib import Path
import unittest
from unittest.mock import patch

SPEC = importlib.util.spec_from_file_location("resolver", Path(__file__).with_name("resolve-release-ci.py"))
resolver = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(resolver)
REPO = "HallelujahHomeChurch/hhc-web-api"
COMMIT, HEAD, PARENT, TESTED, TREE = (letter * 40 for letter in "abcde")


class AdmissionTests(unittest.TestCase):
    def setUp(self):
        self.pr = {"merged_at": "now", "merge_commit_sha": COMMIT, "head": {"sha": HEAD},
                   "base": {"ref": "main", "repo": {"full_name": REPO}}}
        self.run = {"id": 101, "run_attempt": 1, "path": ".github/workflows/ci.yml", "conclusion": "success", "head_sha": HEAD,
                    "head_repository": {"full_name": REPO}, "event": "pull_request", "head_branch": "feature"}
        self.jobs = [{"name": name, "conclusion": "success"} for name in ("changes", "verify", "verify_policy", "verify_go", "verify_image", "prepare_extractor", *(f"verify_extractor ({i})" for i in range(4)))]
        self.artifacts = [{"name": name, "expired": False, "id": index} for index, name in enumerate((f"ci-images-{TESTED}-101-1", "extractor-ci-101-1", f"extractor-promotion-{TESTED}-101-1"), 201)]
        self.snapshot = {"tree": {"sha": TREE}, "parents": [{"sha": PARENT}, {"sha": HEAD}]}
        self.prs = [self.pr]

    def api(self, repo, path):
        self.assertEqual(repo, REPO)
        if path.startswith("commits/"):
            return self.prs
        if path.startswith("actions/workflows/"):
            runs = [self.run] if f"head_sha={self.run['head_sha']}" in path else []
            return {"total_count": len(runs), "workflow_runs": runs}
        if path.endswith("jobs?filter=latest&per_page=100"):
            return {"total_count": len(self.jobs), "jobs": self.jobs}
        if path.endswith("artifacts?per_page=100"):
            return {"total_count": len(self.artifacts), "artifacts": self.artifacts}
        if path == f"git/commits/{TESTED}":
            return self.snapshot
        self.fail(f"unexpected API path: {path}")

    def resolve(self):
        with patch.object(resolver, "api", side_effect=self.api):
            return resolver.resolve(REPO, COMMIT, TREE, PARENT)

    def test_exact_merged_pr(self):
        self.assertEqual(self.resolve(), (101, 1, TESTED, 201, 202, 203))

    def test_manual_main_ci(self):
        self.prs = []
        self.run.update(head_sha=COMMIT, event="workflow_dispatch", head_branch="main")
        self.artifacts = [{**artifact, "name": artifact["name"].replace(TESTED, COMMIT)} for artifact in self.artifacts]
        self.assertEqual(self.resolve(), (101, 1, COMMIT, 201, 202, 203))
        self.run["head_branch"] = "feature"
        with self.assertRaises(ValueError):
            self.resolve()

    def test_stale_tree_and_parent(self):
        self.snapshot["tree"]["sha"] = HEAD
        with self.assertRaises(ValueError):
            self.resolve()
        self.snapshot["tree"]["sha"] = TREE
        self.snapshot["parents"][0]["sha"] = HEAD
        with self.assertRaises(ValueError):
            self.resolve()

    def test_skipped_or_failed_check(self):
        for conclusion in ("skipped", "failure"):
            self.jobs[1]["conclusion"] = conclusion
            with self.assertRaises(ValueError):
                self.resolve()

    def test_missing_expired_or_ambiguous_artifact(self):
        self.artifacts[0]["expired"] = True
        with self.assertRaises(ValueError):
            self.resolve()
        self.artifacts[0]["expired"] = False
        self.artifacts.append(dict(self.artifacts[0]))
        with self.assertRaises(ValueError):
            self.resolve()

    def test_extractor_proof_required(self):
        self.artifacts.pop()
        with self.assertRaises(ValueError):
            self.resolve()


    def test_unmerged_or_untrusted_run(self):
        self.pr["merged_at"] = None
        with self.assertRaises(ValueError):
            self.resolve()
        self.pr["merged_at"] = "now"
        self.run["head_repository"]["full_name"] = "fork/account-api"
        with self.assertRaises(ValueError):
            self.resolve()


class ExtractorProofTests(unittest.TestCase):
    def test_full_release_proof_binds_versions_renderer_and_run(self):
        from promoted_extractor import proof
        from extractor_selection import make_plan, VERSIONS, GROUPS
        pin = json.loads(Path('scripts/extractor-producer.json').read_text())
        plan = make_plan(TESTED, PARENT, 'release', None, 'a' * 64,
                         {v: 'b' * 64 for v in VERSIONS}, None, force=True,
                         image='sha256:' + 'c' * 64,
                         binaries={'parser.test': 'd' * 64, 'extractor.test': 'e' * 64})
        with tempfile.TemporaryDirectory() as temp, patch.dict(os.environ, {'BULLETIN_RENDERER_IMAGE': pin['image']}):
            directory = Path(temp)
            (directory / 'receipts').mkdir()
            (directory / 'release.json').write_text(json.dumps(plan))
            metadata = {'renderer': pin['image'], 'archive': 'f' * 64}
            (directory / 'publication.json').write_text(json.dumps(metadata))
            for group, versions in enumerate(GROUPS):
                receipt = dict(head=TESTED, run='101', attempt='1', mode='release', plan=plan['digest'], image=plan['image'],
                               group=group, entries=[e for v in versions for e in plan['entries'] if e['version'] == v])
                (directory / 'receipts' / f'{group}.json').write_text(json.dumps(receipt))
            self.assertEqual(proof(directory, TESTED, '101', '1')[0], plan)
            with self.assertRaises(AssertionError):
                proof(directory, TESTED, '102', '1')
            metadata['renderer'] = 'wrong'
            (directory / 'publication.json').write_text(json.dumps(metadata))
            with self.assertRaises(AssertionError):
                proof(directory, TESTED, '101', '1')
            metadata['renderer'] = pin['image']
            (directory / 'publication.json').write_text(json.dumps(metadata))
            (directory / 'receipts' / '0.json').unlink()
            with self.assertRaises(AssertionError):
                proof(directory, TESTED, '101', '1')

    def test_published_config_must_match(self):
        spec = importlib.util.spec_from_file_location('published', Path(__file__).with_name('verify-published-image.py'))
        published = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(published)
        ref = 'example.azurecr.io/example/hhc-web-api@sha256:' + 'a' * 64
        expected = 'sha256:' + 'b' * 64
        with patch.object(published.subprocess, 'check_output', return_value=json.dumps({'config': {'digest': expected}})):
            published.verify(ref, expected)
            with self.assertRaises(ValueError):
                published.verify(ref, 'sha256:' + 'c' * 64)


class ImageBundleTests(unittest.TestCase):
    def test_config_and_archive_binding(self):
        import gzip
        spec = importlib.util.spec_from_file_location('bundle', Path(__file__).with_name('ci-image-bundle.py'))
        bundle = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(bundle)
        original_run = bundle.subprocess.run
        config = 'sha256:' + 'a' * 64
        def command(args, **kwargs):
            if args[:2] == ['docker', 'save']:
                Path(args[3]).write_bytes(args[-1].encode())
            elif args[0] == 'gzip':
                original_run(args, **kwargs)
            elif args[:2] == ['docker', 'load']:
                self.assertTrue(Path(args[-1]).is_file())
            else:
                self.fail(args)
        with tempfile.TemporaryDirectory() as temp, patch.object(bundle.subprocess, 'run', side_effect=command), patch.object(bundle, 'archive_config_digest', return_value=config), patch.object(bundle, 'image_config_digest', return_value=config):
            directory = Path(temp) / 'images'
            output = Path(temp) / 'outputs'
            with patch.dict(os.environ, {'GITHUB_OUTPUT': str(output)}):
                bundle.bundle('pack', directory, TESTED)
                self.assertEqual(gzip.decompress((directory / 'api.tar.gz').read_bytes()), b'hhc-web-api:verify')
                bundle.bundle('load', directory, TESTED)
                self.assertIn('api_config=' + config, output.read_text())
                (directory / 'api.tar.gz').write_bytes(b'altered')
                with self.assertRaises(AssertionError):
                    bundle.bundle('load', directory, TESTED)


if __name__ == "__main__":
    unittest.main()
