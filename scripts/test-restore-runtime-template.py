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

    def test_ai_switch_preserves_each_predecessor(self):
        import runpy
        check=runpy.run_path(str(Path(__file__).with_name("private-ai.py")))["check_catalog"]
        off=dict(perMinute=0,perDay=0,monthly=0)
        direct=dict(enabled=False,pdfEnabled=False,assistantEnabled=False,assistantLimits=off,cms="",assistant="",pdf="",origin="")
        private=dict(enabled=True,pdfEnabled=False,assistantEnabled=False,assistantLimits=off,cms="a"*32,assistant="b"*32,pdf="c"*32,origin="https://hhc-ai-api.internal.test.region.azurecontainerapps.io")
        old=[dict(name="azure-openai-api-key",url="https://runtime.vault.azure.net/secrets/hhc-web-azure-openai-api-key")]
        both=old+[dict(name=f"ai-{key}-token",url=f"https://legacy.vault.azure.net/secrets/hhc-ai-api-{key}-token/{private[key]}") for key in ("cms","assistant")]
        pdf=[dict(name="ai-pdf-token",url="https://legacy.vault.azure.net/secrets/hhc-ai-api-pdf-token/"+private["pdf"])]
        changed=runpy.run_path(str(Path(__file__).with_name("private-ai.py")))["pdf_route_changed"]
        route=[dict(name="HHC_AI_URL",value=private["origin"]),dict(name="HHC_AI_PDF_TOKEN",secretRef="ai-pdf-token")]
        active=dict(private,pdfEnabled=True)
        self.assertFalse(changed(active,route))
        self.assertFalse(changed(direct,[]))
        self.assertTrue(changed(private,route))
        self.assertTrue(changed(active,[]))
        self.assertTrue(changed(active,[dict(route[0],value=private["origin"].replace(".test.",".previous.")),route[1]]))
        with self.assertRaises(ValueError):
            changed(active,[route[0],dict(route[1],secretRef="wrong-slot")])
        azure=dict(AZURE_OPENAI_ENDPOINT="https://fixture.invalid",AZURE_OPENAI_DEPLOYMENT="fixture",AZURE_OPENAI_RAI_POLICY="policy",BULLETIN_LLM_EXTRACTION_ENABLED="true")
        legacy=[dict(name=k,value=v) for k,v in azure.items()]+[dict(name="AZURE_OPENAI_API_KEY",secretRef="azure-openai-api-key")]
        with self.assertRaises(ValueError):
            changed(active,[],azure)
        self.assertTrue(changed(active,[],dict(azure,BULLETIN_LLM_EXTRACTION_ENABLED="false")))
        self.assertFalse(changed(active,route,azure))
        with self.assertRaises(ValueError):
            changed(active,legacy[:1],azure)
        self.assertFalse(changed(direct,legacy,azure))
        self.assertTrue(changed(direct,legacy,dict(azure,AZURE_OPENAI_ENDPOINT="https://changed.invalid")))
        self.assertTrue(changed(direct,legacy,dict(azure,AZURE_OPENAI_DEPLOYMENT="changed")))
        verify=runpy.run_path(str(Path(__file__).with_name("private-ai.py")))["verify_api"]
        verify(direct,legacy,azure)
        api=[legacy[3],route[0],dict(name="HHC_AI_CMS_TOKEN",secretRef="ai-cms-token")]
        verify(private,api,azure)
        limits=dict(perMinute=2,perDay=3,monthly=10)
        console=dict(private,assistantEnabled=True,assistantLimits=limits)
        settings=[
            dict(name="HHC_AI_ASSISTANT_URL",value=private["origin"]),
            dict(name="HHC_AI_ASSISTANT_TOKEN",secretRef="ai-assistant-token"),
            dict(name="STAFF_ASSISTANT_ENABLED",value="true"),
            dict(name="STAFF_ASSISTANT_CONSOLE_ENABLED",value="true"),
            dict(name="STAFF_ASSISTANT_PER_MINUTE",value="2"),
            dict(name="STAFF_ASSISTANT_PER_DAY",value="3"),
            dict(name="STAFF_ASSISTANT_MONTHLY_LIMIT",value="10"),
        ]
        verify(console,api+settings,azure)
        verify(dict(console,enabled=False),legacy+settings,azure)
        self.assertFalse(changed(dict(console,pdfEnabled=True),route,azure))
        for invalid in [None, {}, dict(limits,extra=1)] + [
                dict(limits,**{key:value}) for key in limits for value in (0,-1,True,1.5,"2",2**31)]:
            with self.assertRaises(ValueError):
                verify(dict(console,assistantLimits=invalid),api+settings,azure)
        for index in range(len(settings)):
            with self.assertRaises(ValueError):
                verify(console,api+settings[:index]+settings[index+1:],azure)
        for extra in [settings[3],dict(name="STAFF_ASSISTANT_REGISTRATION_ENABLED",value="true")]:
            with self.assertRaises(ValueError):
                verify(console,api+settings+[extra],azure)
            with self.assertRaises(ValueError):
                verify(private,api+[extra],azure)
            with self.assertRaises(ValueError):
                changed(active,route+[extra],azure)
        metadata = dict(name="AZURE_OPENAI_DEPLOYMENT", value="fixture")
        verify(private, api+[metadata], azure)
        self.assertFalse(changed(active,route+[metadata],azure))
        self.assertTrue(changed(private,route+[metadata],azure))
        with self.assertRaises(ValueError):
            changed(direct,route+[metadata],azure)
        for invalid in [dict(metadata,value="unexpected"),dict(metadata,secretRef="wrong")]:
            with self.assertRaises(ValueError):
                verify(private, api+[invalid], azure)
            with self.assertRaises(ValueError):
                changed(active,route+[invalid],azure)
        with self.assertRaises(ValueError):
            verify(private,legacy,azure)
        with self.assertRaises(ValueError):
            verify(private,api+[legacy[0]],azure)
        check(private,pdf,"legacy","runtime",True,pdf=True)
        with self.assertRaises(ValueError):
            check(dict(private,pdf="e"*32),pdf,"legacy","runtime",True,pdf=True)
        with self.assertRaises(ValueError):
            check(dict(private,assistantEnabled="false"),pdf,"legacy","runtime",True,pdf=True)
        check(private,old,"legacy","runtime",True)
        check(dict(private,enabled=False),both,"legacy","runtime",True)
        for cfg,azure in [(direct,True),(private,False),(dict(private,cms="e"*32),True)]:
            with self.assertRaises(ValueError):
                check(cfg,both,"legacy","runtime",azure)

    def test_azure_failure_is_redacted(self):
        with patch.object(restore.subprocess,'run',return_value=subprocess.CompletedProcess([],1,'','sensitive-marker')):
            with self.assertRaisesRegex(ValueError,'values withheld') as caught:restore.azure('anything')
            self.assertNotIn('sensitive-marker',str(caught.exception))

if __name__=='__main__':unittest.main()
