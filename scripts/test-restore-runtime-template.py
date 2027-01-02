import test_no_cloud
import copy
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import unittest
from unittest.mock import patch

spec=importlib.util.spec_from_file_location('restore',Path(__file__).with_name('restore-runtime-template.py'))
restore=importlib.util.module_from_spec(spec);spec.loader.exec_module(restore)

class Restore(unittest.TestCase):
    def test_restores_entire_predecessor_without_candidate_manifest(self):
        resource,container=next(iter(restore.CONTAINERS.items()))
        image='example.azurecr.io/example/'+resource+'@sha256:'+'a'*64
        old={'containers':[{'name':container,'image':image,'env':[{'name':'POOL','value':'old'},{'name':'TOKEN','secretRef':resource+'-existing'}],'resources':{'cpu':0.5},'probes':[{'type':'Liveness'}]}],'scale':{'minReplicas':1},'revisionSuffix':'old'}
        current={'id':'/subscriptions/11111111-1111-4111-8111-111111111111/resourceGroups/example-group/providers/Microsoft.App/containerApps/'+resource,'properties':{'configuration':{'secrets':[{'name':'existing'}],'dapr':{'enabled':False,'appId':resource},'ingress':{'external':False,'targetPort':10001,'traffic':[{'latestRevision':True,'weight':100}]}},'template':{'containers':[{'name':container,'image':'failed','env':[{'name':'POOL','value':'bad'}]}]}}}
        before=copy.deepcopy(old)
        for scope in [False,True] if resource=='hhc-web' else [False]:
            with patch.dict(os.environ,{'GITHUB_RUN_ID':'123','GITHUB_RUN_ATTEMPT':'1'}),patch.object(restore.subprocess,'run',side_effect=[subprocess.CompletedProcess([],0,json.dumps(current),''),subprocess.CompletedProcess([],0,json.dumps({'properties':{'template':old}}),''),subprocess.CompletedProcess([],0,'','')]) as command:
                restore.restore(resource,resource+'--healthy',image,False if scope else None,True if scope else None)
            args,kwargs=command.call_args
            payload=json.loads(kwargs['input'])['properties'];expected=copy.deepcopy(old)
            expected['containers'][0]['env'][1]['secretRef']='existing';expected['revisionSuffix']='rollback-123-1'
            self.assertEqual(payload['template'],expected)
            self.assertEqual(old,before)
            self.assertIn('@/dev/stdin',args[0]);self.assertNotIn('POOL',' '.join(args[0]))
            if scope:
                self.assertIsNone(payload['configuration']['ingress'])
                self.assertTrue(payload['configuration']['dapr']['enabled'])
            else:self.assertNotIn('configuration',payload)

    def test_private_predecessor(self):
        import runpy
        api = runpy.run_path(str(Path(__file__).with_name("private-ai.py")))
        cfg = json.loads(api["FILE"].read_text())
        cfg.update(translation="a"*32, summary="b"*32, classification="c"*32, recognition="d"*32)
        for bad in (dict(cfg, origin="https://wrong.invalid"), dict(cfg,summary=cfg["translation"]), dict(cfg,recognition="")):
            with self.assertRaises(ValueError):
                api["validate"](bad)
        for pdf, keys in [(False,api["CMS"]), (True,api["PDF"])]:
            env = [dict(name="HHC_AI_URL",value=cfg["origin"])]
            slots = []
            for k in keys:
                name = f"ai-{k}-token"
                env.append(dict(name=f"HHC_AI_{k.upper()}_TOKEN",secretRef=name))
                slots.append(dict(name=name,url=f"https://legacy.vault.azure.net/secrets/hhc-ai-{k}-token/{cfg[k]}"))
            self.assertTrue(api["check_route"](cfg,env,pdf))
            api["check_catalog"](cfg,slots,"legacy",pdf)
            for bad in (env[:-1], env+env, env+[dict(name="AZURE_OPENAI_ENDPOINT", value="https://wrong.invalid")],
                        [dict(env[0],value="https://wrong.invalid")]+env[1:], env[:-1]+[dict(env[-1],value="inline")]):
                with self.assertRaises(ValueError):
                    api["check_route"](cfg,bad,pdf)
            for bad in (slots[:-1], slots+slots, slots+[dict(name="ai-cms-token")], slots+[dict(name="azure-openai-api-key")],
                        [dict(slots[0],url=slots[0]["url"]+"0"), slots[1]]):
                with self.assertRaises(ValueError):
                    api["check_catalog"](cfg,bad,"legacy",pdf)
            if not pdf:
                activated = env + [dict(name="BULLETIN_LLM_EXTRACTION_ENABLED", value="true")]
                api["verify_api"](cfg,activated,dict(BULLETIN_LLM_EXTRACTION_ENABLED="true"))
                with self.assertRaises(ValueError):
                    api["verify_api"](cfg,activated,dict(BULLETIN_LLM_EXTRACTION_ENABLED="false"))


    def test_private_api_recovery_rehearsal(self):
        import runpy
        from deployment_config import required, resource_scope
        api = runpy.run_path(str(Path(__file__).with_name("private-ai.py")))
        cfg = json.loads(api["FILE"].read_text())
        cfg.update(translation="a"*32, summary="b"*32, recognition="c"*32, classification="d"*32)
        resource = "hhc-web-api"
        image = "example.azurecr.io/example/hhc-web-api@sha256:" + "a"*64
        provider = "/providers/Microsoft.ManagedIdentity/userAssignedIdentities/"
        primary = resource_scope() + provider + "hhc-web-api-identity"
        prefix = "/subscriptions/" + required("AZURE_SUBSCRIPTION_ID") + "/resourceGroups/hhc-ai" + provider + "hhc-ai-caller-"
        identities = {primary:{}}
        env = [dict(name="POOL",value="old"),dict(name="HHC_AI_URL",value=cfg["origin"])]
        slots = []
        for key in api["CMS"]:
            identities[prefix + key] = {}
            name = "ai-" + key + "-token"
            env.append(dict(name="HHC_AI_" + key.upper() + "_TOKEN",secretRef=name))
            slots.append(dict(name=name,identity=prefix+key,keyVaultUrl=f"https://example-legacy-kv.vault.azure.net/secrets/hhc-ai-{key}-token/{cfg[key]}"))
        current = dict(id=resource_scope()+"/providers/Microsoft.App/containerApps/"+resource,
                       identity=dict(type="UserAssigned",userAssignedIdentities=identities),
                       properties=dict(configuration=dict(secrets=slots)))
        template = dict(containers=[dict(name=resource,image=image,env=env)],scale=dict(minReplicas=1))
        for mutation in ("ok","wrong-key","wrong-identity","unexpected-caller","wrong-origin","retired"):
            live, predecessor = copy.deepcopy(current), copy.deepcopy(template)
            bindings = live["properties"]["configuration"]["secrets"]
            fields = predecessor["containers"][0]["env"]
            if mutation == "wrong-key":
                bindings[0]["keyVaultUrl"] += "0"
            elif mutation == "wrong-identity":
                bindings[0]["identity"] = primary
            elif mutation == "unexpected-caller":
                live["identity"]["userAssignedIdentities"]["other"] = {}
            elif mutation == "wrong-origin":
                fields[1]["value"] = "https://wrong.invalid"
            elif mutation == "retired":
                fields.append(dict(name="AZURE_OPENAI_ENDPOINT",value="https://wrong.invalid"))
            with self.subTest(mutation=mutation), patch.dict(os.environ,GITHUB_RUN_ID="8",GITHUB_RUN_ATTEMPT="2"), \
                    patch.object(Path,"read_text",return_value=json.dumps(cfg)), \
                    patch.object(restore,"azure",side_effect=[live,dict(properties=dict(template=predecessor)),None]) as transport:
                if mutation == "ok":
                    restore.restore(resource,resource+"--healthy",image)
                    self.assertEqual(transport.call_args.kwargs["body"],dict(properties=dict(template=dict(template,revisionSuffix="rollback-8-2"))))
                else:
                    with self.assertRaises(ValueError):
                        restore.restore(resource,resource+"--healthy",image)
                    self.assertEqual(transport.call_count,2)

    def test_azure_failure_is_redacted(self):
        with patch.object(restore.subprocess,'run',return_value=subprocess.CompletedProcess([],1,'','sensitive-marker')):
            with self.assertRaisesRegex(ValueError,'values withheld') as caught:restore.azure('anything')
            self.assertNotIn('sensitive-marker',str(caught.exception))

if __name__=='__main__':unittest.main()
