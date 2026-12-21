import copy, unittest
from upgrade_contract import (Refuse,TABLES,counts,mounts,report,implicit_permission_mount,one_shot,ongoing)
U='aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa'
class Contracts(unittest.TestCase):
    def archive(self):
        return dict(operation='inspect',mode='application-only',format=2,archive_sha256='b'*64,manifest_sha256='c'*64,
                    library_inventory_sha256='d'*64,source_instance=U,library_snapshot=U,archive_bytes=272,
                    restorable_table_rows={n:0 for n in TABLES},excluded_counts={'browser_sessions':1,'jobs':0})
    def test_01_zero_omission_is_contractual(self):
        self.assertEqual(report(self.archive(),'inspect')['library_objects_required'],0)
        for changed in ({'library_objects_required':False},{'library_objects_required':-1},{'library_bytes_not_archived':9},{'manifest_sha256':None}):
            with self.assertRaises(Refuse):report(dict(self.archive(),**changed),'inspect')
    def test_02_mount_order_only(self):
        a=dict(Type='bind',Source='/x',Destination='/tls',RW=False,Mode='ro',Propagation='rprivate')
        b=dict(Type='volume',Source='/v',Destination='/store',RW=True,Mode='rw',Propagation='',Driver='local',Name='isolated')
        self.assertEqual(mounts([a,b]),mounts([b,a]))
        self.assertNotEqual(mounts([a,b]),mounts([a,dict(b,RW=False)]))
        for broken in ([a,a],[dict(a,Destination='n')]):
            with self.assertRaises(Refuse):mounts(broken)
    def test_03_table_vector_complete_and_typed(self):
        self.assertEqual(len(counts({n:0 for n in TABLES})),11)
        for x in ({'users':1},{n:False for n in TABLES},{n:'1' for n in TABLES}):
            with self.assertRaises(Refuse):counts(x)
    def test_04_one_shot_requires_exit_zero(self):
        self.assertTrue(one_shot({'State':{'Status':'exited','ExitCode':0}}))
        self.assertFalse(one_shot({'State':{'Status':'exited','ExitCode':1}}))
        self.assertFalse(one_shot({'State':{'Status':'running','ExitCode':0}}))
    def test_05_one_declared_exclusive_anonymous_mount(self):
        n='e'*64;p='/var/lib/postgresql/data';m=dict(Type='volume',Destination=p,Name=n,Driver='local',RW=True)
        v={'Name':n,'Scope':'local','Driver':'local','Labels':{'com.docker.volume.anonymous':''}}
        self.assertTrue(implicit_permission_mount(m,{p:{}},v,['x'],p,set()))
        self.assertFalse(implicit_permission_mount(m,{p:{}},v,['x','y'],p,set()))
        self.assertFalse(implicit_permission_mount(m,{p:{}},v,['x'],p,{n}))
        self.assertFalse(implicit_permission_mount(dict(m,Type='bind'),{p:{}},v,['x'],p,set()))
    def test_06_running_without_healthcheck_is_worker_lifecycle_only(self):
        i={'State':{'Status':'running','Pid':108},'Config':{}}
        self.assertTrue(ongoing(i,True));self.assertFalse(ongoing(i,False))
        j=copy.deepcopy(i);j['Config']['Healthcheck']={'Test':['CMD','check']}
        self.assertFalse(ongoing(j,True))
        j=copy.deepcopy(i);j['State']['Status']='exited'
        self.assertFalse(ongoing(j,True))
if __name__=='__main__':unittest.main()
