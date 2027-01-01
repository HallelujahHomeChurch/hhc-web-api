#!/usr/bin/env python3
import test_no_cloud
import importlib.util
import json
import os
import re
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('runtime', Path(__file__).with_name('verify-release-runtime.py'))
runtime = importlib.util.module_from_spec(spec)
spec.loader.exec_module(runtime)
IMAGE = 'example.azurecr.io/example/hhc-web@sha256:' + 'a' * 64
APP = {'latest': 'hhc-web--candidate', 'ready': 'hhc-web--candidate', 'traffic': None, 'ingress': False}
REVISION = {'active': True, 'health': 'Healthy', 'provisioning': 'Provisioned', 'running': 'Running', 'images': [IMAGE]}


class RuntimeVerification(unittest.TestCase):
    def observe(self, app=None, revision=None, expected='hhc-web--candidate'):
        with patch.dict(os.environ, RESOURCE_GROUP='fixture'), patch.object(runtime, 'azure', side_effect=[app or APP, revision or REVISION]):
            return runtime.observe('hhc-web', expected, IMAGE)[0]

    def test_rollback_steps_require_explicit_negative_evidence(self):
        workflow = Path(os.environ.get("HHC_TEST_RELEASE_WORKFLOW", ".github/workflows/release.yml")).read_text()
        self.assertNotIn('containerapp exec', workflow)
        self.assertLess(workflow.index('name: Capture CMS locations alias release state'),workflow.index('name: Reject destructive infrastructure changes'))
        self.assertLess(workflow.index('name: Verify persisted bulletin serving state'),workflow.index('name: Reject destructive infrastructure changes'))
        self.assertLess(workflow.index('name: Update release jobs'),workflow.index('name: Run migrations with bulletin cutover paused'))
        self.assertIn('BULLETIN_ROLLBACK_PENDING:-',workflow)
        self.assertLess(workflow.index('name: Read pending bulletin recovery before forward checks'),workflow.index('name: Reject destructive infrastructure changes'))
        self.assertLess(workflow.index('name: Resume persisted bulletin rollback'),workflow.index('name: Capture rollback revision'))
        self.assertIn("steps.bulletin_resume_recovery.outcome == 'failure'",workflow)
        self.assertIn("env.BULLETIN_WATERMARK_RECOVERY_NEEDED == '1'",workflow)
        self.assertIn("env.BULLETIN_WATERMARK_RECOVERY_NEEDED == '0'",workflow)
        self.assertIn('runtimeRevisionSuffix="bulletin-${GITHUB_RUN_ID}-${GITHUB_RUN_ATTEMPT}"',workflow)
        for block in workflow.split('      - name: '):
            if block.startswith(('Restore previous watermark', 'Disable and restore failed extractor', 'Verify recovered runtime')):
                self.assertIn("steps.recovery.outputs.required == 'true'", block)
            if block.startswith('Verify paused bulletin recovery'):
                self.assertIn("steps.bulletin_cutover_open.outcome != 'success'", block)
            if block.startswith('Verify compatible bulletin rollback pair'):
                self.assertIn("steps.bulletin_recovery_preflight.outcome == 'success'", block)
                self.assertNotIn("steps.recovery.outputs.required", block)
            if block.startswith("Roll back failed runtime"):
                self.assertIn("steps.bulletin_cutover_rollback.outcome == 'success'",block)
                self.assertNotIn("steps.recovery.outputs.required",block)
            if block.startswith('Verify rolled back runtime'):
                for step in ('bulletin_cutover_rollback', 'bulletin_restore_extractor', 'bulletin_restore_api'):
                    self.assertIn(f"steps.{step}.outcome == 'success'", block)
            if block.startswith('Reopen only the verified prior bulletin pair'):
                self.assertIn("steps.bulletin_verify_rollback.outcome == 'success'", block)

    def test_pending_rollback_rerun_uses_original_state_and_does_not_skip_watermark(self):
        workflow=Path(os.environ.get("HHC_TEST_RELEASE_WORKFLOW", ".github/workflows/release.yml")).read_text()
        steps={block.splitlines()[0]:block for block in workflow.split("      - name: ")[1:]}
        env={"BULLETIN_PREDECESSOR_RESTORED":"1","BULLETIN_RECOVERY_REQUIRED":"1","BULLETIN_WATERMARK_MAY_HAVE_CHANGED":"1","BULLETIN_WATERMARK_RECOVERY_NEEDED":"1"}
        outcomes={"bulletin_cutover_prepare":"skipped","bulletin_cutover_open":"skipped","bulletin_resume_recovery":"failure",
                  "deploy_runtime":"skipped","deploy_extractor":"skipped","deploy_watermark":"skipped"}
        def enabled(name):
            condition=re.search(r"^        if: \$\{\{ (.+) \}\}$",steps[name],re.M).group(1)
            condition=re.sub(r"steps\.([a-z_]+)\.outcome",lambda m:repr(outcomes.get(m[1],"skipped")),condition)
            condition=re.sub(r"steps\.recovery\.outputs\.required",repr("false"),condition)
            condition=re.sub(r"env\.([A-Z_]+)",lambda m:repr(env.get(m[1],"")),condition)
            condition=condition.replace("failure()","True").replace("&&"," and ").replace("||"," or ")
            return eval(condition,{"__builtins__":{}},{})
        self.assertFalse(enabled("Capture rollback revision"))
        self.assertFalse(enabled("Capture CMS locations alias release state"))
        self.assertTrue(enabled("Resume persisted bulletin rollback"))
        # A refused/unknown preflight must never select either writer restore,
        # even when the original persisted watermark exposure flag is set.
        for recovery_state in ("failure", "skipped"):
            outcomes["bulletin_recovery_preflight"]=recovery_state
            self.assertFalse(enabled("Verify compatible bulletin rollback pair"))
            self.assertFalse(enabled("Roll back watermark Job to the previous worker App"))
            self.assertFalse(enabled("Roll back failed runtime"))
        outcomes["bulletin_recovery_preflight"]="success"
        self.assertTrue(enabled("Verify compatible bulletin rollback pair"))
        outcomes["bulletin_cutover_rollback"]="failure"
        self.assertTrue(enabled("Authorize durable watermark recovery attempt"))
        self.assertFalse(enabled("Roll back watermark Job to the previous worker App"))
        outcomes["bulletin_watermark_authorize"]="success"
        self.assertTrue(enabled("Roll back watermark Job to the previous worker App"))
        self.assertFalse(enabled("Roll back failed runtime"))
        self.assertFalse(enabled("Restore previous extractor trigger and image"))
        outcomes["bulletin_cutover_rollback"]="success"
        self.assertTrue(enabled("Restore previous extractor trigger and image"))
        self.assertTrue(enabled("Roll back failed runtime"))
        self.assertTrue(enabled("Roll back watermark Job to the previous worker App"))
        outcomes.update(bulletin_restore_api="success",bulletin_restore_extractor="success")
        self.assertFalse(enabled("Verify rolled back runtime"))
        outcomes["bulletin_restore_watermark"]="success"
        self.assertTrue(enabled("Verify rolled back runtime"))
        self.assertFalse(enabled("Reopen only the verified prior bulletin pair"))
        outcomes["bulletin_verify_rollback"]="success"
        self.assertTrue(enabled("Reopen only the verified prior bulletin pair"))
        # A lost successful open receipt or a later output failure may leave
        # the runner's exposure flag set. Neither permits recovery writes.
        for open_state, preflight_state in (("failure", "failure"), ("success", "skipped")):
            outcomes.update(bulletin_cutover_prepare="success", bulletin_cutover_open=open_state,
                            bulletin_resume_recovery="skipped", bulletin_recovery_preflight=preflight_state,
                            bulletin_cutover_rollback="skipped", bulletin_watermark_authorize="skipped",
                            bulletin_verify_rollback="skipped")
            self.assertFalse(enabled("Authorize durable watermark recovery attempt"))
            self.assertFalse(enabled("Roll back watermark Job to the previous worker App"))
            self.assertFalse(enabled("Roll back failed runtime"))
            self.assertFalse(enabled("Reopen only the verified prior bulletin pair"))

    def test_exact_healthy_revision_with_or_without_ingress(self):
        self.assertEqual(self.observe(), 0)
        for rule in [{'revisionName': APP['latest'], 'weight': 100}, {'latestRevision': True, 'weight': 100}]:
            self.assertEqual(self.observe(app={**APP, 'ingress': True, 'traffic': [rule]}), 0)

    def test_running_states_and_strict_traffic_schema(self):
        self.assertEqual(self.observe(revision={**REVISION, 'running': 'RunningAtMaxScale'}), 0)
        for running in ('Failed', 'Degraded'):
            self.assertEqual(self.observe(revision={**REVISION, 'running': running}), 10)
        for traffic in [[{'latestRevision': True, 'weight': 100}, {'revisionName': 'old', 'weight': 10}],
                        [{'latestRevision': True, 'weight': '100'}], [{'latestRevision': True, 'weight': True}],
                        [{'latestRevision': True, 'revisionName': 'old', 'weight': 100}],
                        [{'latestRevision': 'true', 'weight': 100}], [{'weight': 100}], [None]]:
            self.assertEqual(self.observe(app={**APP, 'ingress': True, 'traffic': traffic}), 20)

    def test_stale_identity_or_incomplete_traffic_is_unverified(self):
        for state in [{**APP, 'ready': 'old'}, {**APP, 'latest': 'old'}, {**APP, 'ingress': True, 'traffic': []},
                      {**APP, 'ingress': True, 'traffic': [{'revisionName': 'old', 'weight': 100}]}]:
            self.assertEqual(self.observe(app=state), 20)
        self.assertEqual(self.observe(revision={**REVISION, 'images': [IMAGE + 'b']}), 20)
        self.assertEqual(self.observe(revision={**REVISION, 'active': False}), 20)

    def test_known_application_negative(self):
        self.assertEqual(self.observe(revision={**REVISION, 'health': 'Unhealthy'}), 10)
        self.assertEqual(self.observe(revision={**REVISION, 'provisioning': 'Failed'}), 10)
        self.assertEqual(self.observe(revision={**REVISION, 'health': 'Unknown'}), 20)

    def test_recovery_requires_observed_failure_not_failed_request(self):
        with patch.dict(os.environ, {'FAILED_DEPLOYMENTS': '["deployment"]', 'RESOURCE_GROUP': 'fixture'}):
            with patch.object(runtime, 'azure', return_value='Failed'):
                self.assertEqual(runtime.recovery(), 10)
            with patch.object(runtime, 'azure', side_effect=ValueError('ARM429')):
                with self.assertRaises(ValueError):
                    runtime.recovery()

    def test_channel_failure_never_selects_rollback(self):
        for error in [ValueError('ARM429'), ValueError('ARM403'), KeyError('missing'), TypeError('malformed')]:
            with tempfile.TemporaryDirectory() as folder, patch.dict(os.environ, {'GITHUB_OUTPUT': folder + '/output'}), patch.object(runtime.sys, 'argv', ['runtime', 'recovery']), patch.object(runtime, 'recovery', side_effect=error):
                self.assertEqual(runtime.main(), 0)
                self.assertEqual(Path(folder, 'output').read_text(), 'required=false\n')

    def test_only_negative_selects_rollback(self):
        for result, required in [(0, 'false'), (10, 'true'), (20, 'false')]:
            with tempfile.TemporaryDirectory() as folder, patch.dict(os.environ, {'GITHUB_OUTPUT': folder + '/output'}), patch.object(runtime.sys, 'argv', ['runtime', 'recovery']), patch.object(runtime, 'recovery', return_value=result):
                self.assertEqual(runtime.main(), 0)
                self.assertEqual(Path(folder, 'output').read_text(), 'required=' + required + '\n')

    def test_bulletin_recovery_distinguishes_unknown_from_healthy(self):
        for result in (0, 10, 20):
            with tempfile.TemporaryDirectory() as folder, patch.dict(os.environ, {'GITHUB_OUTPUT': folder+'/output', 'BULLETIN_RECOVERY_RESULT': '1'}), patch.object(runtime.sys, 'argv', ['runtime', 'recovery']), patch.object(runtime, 'recovery', return_value=result):
                self.assertEqual(runtime.main(), 0)
                self.assertIn('result='+str(result)+'\n', Path(folder, 'output').read_text())

    def test_confirmed_negative_stops_without_sleep_or_publishing_candidate(self):
        with tempfile.TemporaryDirectory() as folder, patch.dict(os.environ, {'RESOURCE_GROUP': 'fixture', 'GITHUB_ENV': folder + '/env', 'CANDIDATE_REVISION': APP['latest'], 'APP_NAME': 'hhc-web', 'IMAGE_REF': IMAGE}), patch.object(runtime.sys, 'argv', ['runtime']), patch.object(runtime, 'observe', wraps=runtime.observe) as probe, patch.object(runtime, 'azure', side_effect=[APP, {**REVISION, 'running': 'Failed'}]) as azure, patch.object(runtime.time, 'sleep') as sleep:
            self.assertEqual(runtime.main(), 10)
            self.assertEqual(probe.call_count, 1)
            self.assertEqual(azure.call_count, 2)
            sleep.assert_not_called()
            self.assertFalse(Path(folder, 'env').exists())

    def test_verification_pins_candidate_and_bounds_pending_state(self):
        with tempfile.TemporaryDirectory() as folder, patch.dict(os.environ, {'GITHUB_ENV': folder + '/env', 'APP_NAME': 'hhc-web', 'IMAGE_REF': IMAGE}), patch.object(runtime.sys, 'argv', ['runtime']), patch.object(runtime, 'observe', return_value=(0, APP['latest'])):
            self.assertEqual(runtime.main(), 0)
            self.assertEqual(Path(folder, 'env').read_text(), 'CANDIDATE_REVISION=' + APP['latest'] + '\n')
        with patch.dict(os.environ, {'APP_NAME': 'hhc-web', 'IMAGE_REF': IMAGE}), patch.object(runtime.sys, 'argv', ['runtime']), patch.object(runtime, 'observe', return_value=(20, APP['latest'])) as probe, patch.object(runtime.time, 'sleep') as sleep:
            self.assertEqual(runtime.main(), 20)
            self.assertEqual(probe.call_count, 60)
            self.assertEqual(sleep.call_count, 59)


class ConfigurationRecovery(unittest.TestCase):
    def test_confirmed_config_mismatch_and_unknown_metadata(self):
        app = {**APP, 'ingress': True, 'traffic': [{'latestRevision': True, 'weight': 100}]}
        revision = {**REVISION, 'cpu': 0.5, 'memory': '1Gi', 'automatic': [{'value': 'true', 'secretRef': None}]}
        env = {'RESOURCE_GROUP': 'fixture', 'RUNTIME_CPU': '0.5', 'RUNTIME_MEMORY': '1Gi', 'BULLETIN_AUTO_EXTRACTION_ENABLED': 'true'}
        for change, expected in [({}, 0), ({'cpu': 1}, 10), ({'memory': '2Gi'}, 10), ({'automatic': []}, 10),
                                 ({'automatic': [{'value': 'false', 'secretRef': None}]}, 10), ({'cpu': None}, 10)]:
            with patch.dict(os.environ, env), patch.object(runtime, 'azure', side_effect=[app, {**revision, **change}]):
                self.assertEqual(runtime.observe('hhc-web-api', APP['latest'], IMAGE)[0], 20)
            # Bind the profile's actual revision name before judging its configuration.
            bound = {**app, 'latest': 'hhc-web-api--candidate', 'ready': 'hhc-web-api--candidate'}
            with patch.dict(os.environ, env), patch.object(runtime, 'azure', side_effect=[bound, {**revision, **change}]):
                self.assertEqual(runtime.observe('hhc-web-api', bound['latest'], IMAGE)[0], expected)
        with patch.dict(os.environ, env), patch.object(runtime, 'azure', side_effect=[bound, {**revision, 'images': ['other'], 'cpu': 1}]):
            self.assertEqual(runtime.observe('hhc-web-api', bound['latest'], IMAGE)[0], 20)

    def test_actual_workflow_gate_failure_selects_recovery_only_for_readable_mismatch(self):
        workflow = Path(os.environ.get("HHC_TEST_RELEASE_WORKFLOW", ".github/workflows/release.yml")).read_text()
        def step(name):
            block = workflow.split('      - name: ' + name + '\n', 1)[1].split('      - name: ', 1)[0]
            return '\n'.join(line[10:] for line in block.split('        run: |\n', 1)[1].splitlines())
        # One observation exercises the same configuration guard without 60 polling iterations.
        waiting = step('Wait for API revision').replace('{1..60}', '{1..1}')
        deciding = step('Classify recovery')
        image = IMAGE.replace('/hhc-web@', '/hhc-web-api@')
        for change, required in [({'cpu': '1'}, 'true'), ({'memory': '2Gi'}, 'true'), ({'flag': 'false'}, 'true'), ({'read_error': '1'}, 'false')]:
            with tempfile.TemporaryDirectory() as folder:
                tools = Path(folder, 'bin'); tools.mkdir()
                az = tools / 'az'
                az.write_text('''#!/bin/sh
if [ "$READ_ERROR" = 1 ]; then exit 1; fi
while [ "$1" != --query ]; do shift; done
case "$2" in
  properties.latestRevisionName|properties.latestReadyRevisionName) echo hhc-web-api--candidate ;;
  'properties.template.containers[0].image') printf '%s\\n' "$IMAGE_REF" ;;
  'properties.template.containers[0].resources.cpu') printf '%s\\n' "$ACTUAL_CPU" ;;
  'properties.template.containers[0].resources.memory') printf '%s\\n' "$ACTUAL_MEMORY" ;;
  *BULLETIN_AUTO_EXTRACTION_ENABLED*'| [0]') printf '%s\\n' "$ACTUAL_FLAG" ;;
  '{latest:'*) printf '%s\\n' "$APP_JSON" ;;
  '{active:'*) printf '%s\\n' "$REVISION_JSON" ;;
  *) exit 99 ;;
esac
'''); az.chmod(0o755)
                (tools / 'sleep').write_text('#!/bin/sh\nexit 0\n'); (tools / 'sleep').chmod(0o755)
                app = {'latest': 'hhc-web-api--candidate', 'ready': 'hhc-web-api--candidate', 'ingress': True, 'traffic': [{'latestRevision': True, 'weight': 100}]}
                actual = {'cpu': change.get('cpu', '0.5'), 'memory': change.get('memory', '1Gi'), 'flag': change.get('flag', 'true')}
                revision = {**REVISION, 'images': [image], 'cpu': float(actual['cpu']), 'memory': actual['memory'], 'automatic': [{'value': actual['flag'], 'secretRef': None}]}
                env = {**os.environ, 'PATH': str(tools) + os.pathsep + os.environ['PATH'], 'RESOURCE_GROUP': 'fixture', 'API_APP_NAME': 'hhc-web-api', 'IMAGE_REF': image,
                       'CANDIDATE_REVISION': '', 'GITHUB_ENV': folder + '/env', 'GITHUB_OUTPUT': folder + '/output',
                       'RUNTIME_CPU': '0.5', 'RUNTIME_MEMORY': '1Gi', 'BULLETIN_AUTO_EXTRACTION_ENABLED': 'true',
                       'RUNTIME_OUTCOME': 'success', 'WATERMARK_OUTCOME': 'skipped', 'EXTRACTOR_OUTCOME': 'skipped', 'GITHUB_RUN_ID': '1', 'GITHUB_RUN_ATTEMPT': '1',
                       'READ_ERROR': change.get('read_error', '0'), 'ACTUAL_CPU': actual['cpu'], 'ACTUAL_MEMORY': actual['memory'], 'ACTUAL_FLAG': actual['flag'],
                       'APP_JSON': json.dumps(app), 'REVISION_JSON': json.dumps(revision)}
                gate = runtime.subprocess.run(['bash', '-euo', 'pipefail', '-c', waiting], env=env, capture_output=True, text=True, timeout=30)
                self.assertNotEqual(gate.returncode, 0, change)
                decision = runtime.subprocess.run(['bash', '-euo', 'pipefail', '-c', deciding], env=env, capture_output=True, text=True, timeout=10)
                self.assertEqual(decision.returncode, 0, decision.stderr)
                self.assertEqual(Path(folder, 'output').read_text(), 'required=' + required + '\n', change)


if __name__ == '__main__':
    unittest.main()
