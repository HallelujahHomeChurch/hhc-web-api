#!/bin/sh
set -eu
python3 - <<'PYTEST'
import sys
sys.path.insert(0,'scripts')
import test_no_cloud
import copy,json,os,pathlib,subprocess,sys,tempfile,unittest
IMAGE='example.azurecr.io/example/hhc-web-bulletin-extractor@sha256:'+'a'*64
ID='/subscriptions/11111111-1111-4111-8111-111111111111/resourceGroups/example-group/providers/Microsoft.App/jobs/hhc-web-bulletin-extractor'
API=ID.split('/providers/')[0]+'/providers/Microsoft.ManagedIdentity/userAssignedIdentities/hhc-web-api-identity'
import shutil
PREFIX=ID.split('/resourceGroups/')[0]+'/resourceGroups/hhc-ai/providers/Microsoft.ManagedIdentity/userAssignedIdentities/hhc-ai-caller-'
CFG=json.loads(pathlib.Path('infra/private-ai.json').read_text())
CFG.update(translation='a'*32,summary='b'*32,recognition='c'*32,classification='d'*32)
STUB='''
import json,os,pathlib,sys
args=sys.argv[1:];p=pathlib.Path(os.environ['STATE']);s=json.loads(p.read_text())
if args[0]=='rest':
 body=json.loads(pathlib.Path(args[args.index('--body')+1][1:]).read_text());s['body']=body;p.write_text(json.dumps(s))
 assert args[args.index('--method')+1]=='PATCH'
 if s.get("route"):
  assert list(body["properties"])==["template"]
  sys.exit(0)
 config=body['properties']['configuration'];opposite='eventTriggerConfig' if config['triggerType']=='Schedule' else 'scheduleTriggerConfig'
 assert opposite in config and config[opposite] is None
 assert 'dapr' not in config and 'identitySettings' not in config
 assert 'imageType' not in body['properties']['template']['containers'][0]
 assert args[args.index('--url')+1].endswith('/Microsoft.App/jobs/hhc-web-bulletin-extractor?api-version=2025-01-01')
elif args[:3]==['containerapp','job','show']:
 body=s.get("body",s.get("current"));body['properties']['provisioningState']='Succeeded'
 if s.get('wrong')=='identity':body['identity']['userAssignedIdentities']={}
 elif s.get('wrong') is True:body['properties']['template']['containers'][0]['image']='wrong'
 elif s.get('wrong')=='environment':body['properties']['template']['containers'][0]['env'][0]['value']='false'
 elif s.get('wrong')=='configuration':body['properties']['configuration']['replicaTimeout']=999
 print(json.dumps(body))
else:sys.exit(2)
'''
class Recovery(unittest.TestCase):
 def run_recovery(self,trigger='Schedule',mutate=None,wrong=False,route=False,**overrides):
  config={'dapr':None,'identitySettings':[],'triggerType':trigger,'secrets':[{'name':'database-url','keyVaultUrl':'https://vault.invalid/secrets/jobs'}]}
  config['scheduleTriggerConfig' if trigger=='Schedule' else 'eventTriggerConfig']={'cronExpression':'* * * * *'} if trigger=='Schedule' else {'scale':{'maxExecutions':1}}
  snapshot={'id':ID,'identity':{'type':'UserAssigned','userAssignedIdentities':{API:{'principalId':'readonly'}}},'properties':{'configuration':config,'template':{'containers':[{'imageType':'ContainerImage','image':IMAGE,'env':[{'name':'BULLETIN_EXTRACTION_ENABLED','value':'true'},{'name':'DATABASE_URL','secretRef':'database-url'}]}]}}}
  if mutate:mutate(snapshot)
  current=copy.deepcopy(snapshot)
  if route:
   snapshot["properties"]["template"]["containers"][0]["env"].append({"name":"AZURE_OPENAI_API_KEY","secretRef":"azure-openai-api-key"})
   snapshot["properties"]["template"]["containers"][0]["env"].append({"name":"BULLETIN_LLM_EXTRACTION_ENABLED","value":"false"})
   current["properties"]["configuration"]["secrets"].append({"name":"azure-openai-api-key"})
   container=current["properties"]["template"]["containers"][0]
   container["image"]=IMAGE[:-64]+"b"*64
   container["env"].append({"name":"HHC_AI_PDF_TOKEN","secretRef":"ai-pdf-token"})
   container["env"].extend([{"name":"BULLETIN_LLM_EXTRACTION_ENABLED","value":"true"},{"name":"NEW_OPTION","value":"keep"}])
   overrides["EXTRACTOR_IMAGE_REF"]=container["image"]
  with tempfile.TemporaryDirectory() as d:
   root=pathlib.Path(d);(root/'snapshot').write_text(json.dumps(snapshot));(root/'state').write_text(json.dumps({'wrong':wrong,'route':route,'current':current}))
   (root/'az').write_text('#!'+sys.executable+'\n'+STUB);(root/'az').chmod(0o755)
   env={**os.environ,'PATH':d+os.pathsep+os.environ['PATH'],'STATE':str(root/'state'),'RESOURCE_GROUP':'example-group','PREVIOUS_EXTRACTOR_IMAGE_REF':IMAGE,'PREVIOUS_EXTRACTOR_SNAPSHOT':str(root/'snapshot'),**overrides}
   for folder in ['scripts','infra']:(root/folder).mkdir()
   for script in ['deployment_config.py','private-ai.py','rollback-bulletin-extractor.sh']:shutil.copy(pathlib.Path('scripts')/script,root/'scripts')
   (root/'infra/private-ai.json').write_text(json.dumps(CFG))
   r=subprocess.run(['bash','scripts/rollback-bulletin-extractor.sh']+(['--route-only'] if route else []),cwd=d,env=env,text=True,capture_output=True,timeout=20)
   return r,json.loads((root/'state').read_text())
 def test_restores_both_trigger_kinds_and_activation(self):
  for trigger in ['Schedule','Event']:
   with self.subTest(trigger=trigger):
    r,s=self.run_recovery(trigger);self.assertEqual(r.returncode,0,r.stderr);p=s['body']['properties'];self.assertEqual(p['configuration']['triggerType'],trigger);self.assertEqual(p['template']['containers'][0]['image'],IMAGE);self.assertEqual(p['template']['containers'][0]['env'][0]['value'],'true')
 def test_private_predecessor_identity_restored(self):
  def private(s):
   env=s['properties']['template']['containers'][0]['env']
   env.append(dict(name='HHC_AI_URL',value=CFG['origin']))
   for key in ['recognition','classification']:
    s['identity']['userAssignedIdentities'][PREFIX+key]={}
    env.append(dict(name='HHC_AI_'+key.upper()+'_TOKEN',secretRef='ai-'+key+'-token'))
    s['properties']['configuration']['secrets'].append(dict(name='ai-'+key+'-token',identity=PREFIX+key,keyVaultUrl='https://example-legacy-kv.vault.azure.net/secrets/hhc-ai-'+key+'-token/'+CFG[key]))
  r,s=self.run_recovery('Event',private)
  self.assertEqual(r.returncode,0,r.stderr)
  self.assertEqual(s['body']['identity']['userAssignedIdentities'],{API:{},PREFIX+'classification':{},PREFIX+'recognition':{}})
  for change in (lambda s:s['identity']['userAssignedIdentities'].update({'unexpected':{}}),
                 lambda s:s['properties']['configuration']['secrets'][-1].update(identity=API),
                 lambda s:s['properties']['template']['containers'][0]['env'].pop()):
   r,s=self.run_recovery('Event',lambda s:(private(s),change(s)))
   self.assertNotEqual(r.returncode,0)
   self.assertNotIn('body',s)
 def test_old_route_cannot_return(self):
  r,s=self.run_recovery('Event',route=True)
  self.assertNotEqual(r.returncode,0)
  self.assertNotIn('body',s)
 def test_invalid_snapshots_do_not_write(self):
  for mutate in [lambda s:s.update(id=ID+'-other'),lambda s:s['properties']['configuration'].update(triggerType='Manual'),lambda s:s['properties']['configuration'].update(dapr={'enabled':True}),lambda s:s['properties']['configuration'].update(identitySettings=[{'lifecycle':'None'}]),lambda s:s['properties']['template']['containers'][0].update(imageType='Unknown'),lambda s:s['properties']['configuration']['secrets'][0].update(value='do-not-persist')]:
   r,s=self.run_recovery(mutate=mutate);self.assertNotEqual(r.returncode,0);self.assertNotIn('body',s)
 def test_invalid_inputs_do_not_write(self):
  for env in [{'RESOURCE_GROUP':'other'},{'PREVIOUS_EXTRACTOR_IMAGE_REF':'mutable:tag'}]:
   r,s=self.run_recovery(**env);self.assertNotEqual(r.returncode,0);self.assertNotIn('body',s)
 def test_failed_readback_blocks_recovery_success(self):
  for wrong in [True,'environment','configuration','identity']:
   with self.subTest(wrong=wrong):
    r,_=self.run_recovery(wrong=wrong);self.assertNotEqual(r.returncode,0)
unittest.main()
PYTEST
