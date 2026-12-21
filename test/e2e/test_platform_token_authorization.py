"""Fault injection into the real E2E assertions; no management API mocks in browser runs.

Run: PYTHONPATH=test/e2e python3 -m unittest test_platform_token_authorization -v
"""
import ast
import copy
from pathlib import Path
from types import SimpleNamespace
import unittest
import platform_token_options as options

SOURCE=Path(options.__file__)
def function():
    return next(n for n in ast.parse(SOURCE.read_text()).body if isinstance(n,ast.FunctionDef) and n.name=='test_platform_token_option')
def run(nodes, env):
    exec(compile(ast.fix_missing_locations(ast.Module(body=nodes,type_ignores=[])),str(SOURCE),'exec'),env)

class TokenQuality(unittest.TestCase):
    def test_revoked_write_with_side_effect_is_rejected(self):
        nodes=[]
        for n in function().body:
            if isinstance(n,ast.For) and isinstance(n.target,ast.Tuple) and [x.id for x in n.target.elts if isinstance(x,ast.Name)]==['method','path','body']:
                nodes.append(n)
            if isinstance(n,ast.Assign) and any(isinstance(t,ast.Name) and t.id=='keys_after_token_revoke' for t in n.targets): nodes.append(n)
            if isinstance(n,ast.Expr) and isinstance(n.value,ast.Call) and isinstance(n.value.func,ast.Name) and n.value.func.id=='check' and any(isinstance(x,ast.Name) and x.id=='keys_after_token_revoke' for x in ast.walk(n)): nodes.append(n)
        self.assertEqual(len(nodes),3)
        rows=[]
        def http(base,method,path,copied,body):
            if method=='POST':rows.append({'name':body['name'],'prefix':'gw-unexpected'})
            return 401,{'code':'AUTHENTICATION_REQUIRED'}
        response=SimpleNamespace(status=200,json=lambda:{'items':rows,'total':len(rows),'expiry_policy':{}})
        env={'check':options.check,'collection':options.collection,'http':http,'server':SimpleNamespace(base='http://fixture'),'copied':'revoked','keys_path':'/api/v1/api-keys','key_name':'probe-key','page':SimpleNamespace(request=SimpleNamespace(get=lambda url:response)),'initial_keys':[]}
        with self.assertRaises(AssertionError):run(nodes,env)

    def test_priority_class_failed_readback_is_rejected(self):
        branch=next(n for n in function().body if isinstance(n,ast.If) and isinstance(n.test,ast.Compare) and isinstance(n.test.left,ast.Name) and n.test.left.id=='scope')
        nodes=[];active=False
        for n in branch.orelse:
            if isinstance(n,ast.Assign) and any(isinstance(t,ast.Name) and t.id=='classes_path' for t in n.targets):active=True
            if active:nodes.append(n)
        rows=[]
        def get(url):return SimpleNamespace(status=503,json=lambda:{'items':list(rows),'total':len(rows)})
        def delete(url):rows.clear();return SimpleNamespace(status=204)
        def http(base,method,path,copied,body=None):
            if method=='POST':item=dict(body);rows.append(item);return 201,item
            return 403,{'code':'PLATFORM_TOKEN_READ_ONLY','params':{'scope':'reversible_write'}}
        env={'check':options.check,'priority_classes':options.priority_classes,'http':http,'uuid':options.uuid,'server':SimpleNamespace(base='http://fixture'),'copied':'revoked','scope':'reversible_write','page':SimpleNamespace(request=SimpleNamespace(get=get,delete=delete))}
        with self.assertRaises(AssertionError):run(nodes,env)

    def test_priority_classes_accepts_the_endpoint_wire_contract(self):
        body=self.priority_body()
        self.assertEqual(options.priority_classes(SimpleNamespace(status=200,json=lambda:body)),body['items'])

    @staticmethod
    def priority_body():
        return {'items':[{'name':'normal','display_name':'Normal','description':'','value':0,
                          'builtin':True,'default':True,'deletable':False,'created_at':'2026-12-15T00:00:00Z'}],
                'min_value':-100,'max_value':100,'policies':['fixed','within_ceiling'],
                'default_policy':'fixed','ceiling_policies':['within_ceiling']}

    def test_priority_classes_rejects_bad_wire_and_failed_reads(self):
        body=self.priority_body()
        variants=[None,dict(body,total=1),dict(body,items={}),dict(body,min_value=True),
                  dict(body,default_policy='unknown'),dict(body,ceiling_policies=['unknown'])]
        bad_row=copy.deepcopy(body);bad_row['items'][0]['value']=101;variants.append(bad_row)
        for value in variants:
            with self.subTest(body=value),self.assertRaises(AssertionError):
                options.priority_classes(SimpleNamespace(status=200,json=lambda:value))
        for status in (401,403,500,503):
            with self.subTest(status=status),self.assertRaises(AssertionError):
                options.priority_classes(SimpleNamespace(status=status,json=lambda:body))

if __name__=='__main__':unittest.main(verbosity=2)
