import copy, importlib.util, unittest
from pathlib import Path
path=Path(__file__).with_name('verify-app-only-merge.py')
spec=importlib.util.spec_from_file_location('verify',path)
m=importlib.util.module_from_spec(spec);spec.loader.exec_module(m)

class AppOnly(unittest.TestCase):
 def setUp(self):
  self.old={'services':{'app':{'image':'ghcr.io/dgulan/ylreader@sha256:'+'0'*64,'pull_policy':'never','environment':{'PASSWORD':'dummy'}},'pg':{'image':'test-pg'}},'networks':{'private':{}}}
  self.tag='ylreader-platform-r1-local:fedb3dbbffa4'
 def make(self):
  v=copy.deepcopy(self.old);v['services']['app']['image']=self.tag;return v
 def test_only_app(self):
  self.assertEqual(m.check(self.old,self.make(),self.tag)[1],self.tag)
 def test_reject_other_changes(self):
  for role,k,v in [('app','environment',{}),('app','network_mode','host'),('pg','image','wrong')]:
   new=self.make();new['services'][role][k]=v
   with self.subTest(role=role,k=k),self.assertRaises(ValueError):m.check(self.old,new,self.tag)
if __name__=='__main__':unittest.main()
