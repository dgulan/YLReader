import copy
import importlib.util
import pathlib
import unittest
path=pathlib.Path(__file__).with_name('preflight.py')
spec=importlib.util.spec_from_file_location('preflight',path)
p=importlib.util.module_from_spec(spec)
spec.loader.exec_module(p)
class VerificationContract(unittest.TestCase):
    def setUp(self):
        self.manifest='sha256:'+'1'*64
        self.config='sha256:'+'2'*64
        self.diff=['sha256:'+'3'*64,'sha256:'+'4'*64]
        self.image={'ref':'ghcr.io/dgulan/ylreader-worker@'+self.manifest,'platform_manifest':self.manifest,
                    'config_digest':self.config,'diff_ids':self.diff}
        self.classic={'Os':'linux','Architecture':'amd64','Id':self.config,'RepoDigests':[self.image['ref']],
                      'RootFS':{'Type':'layers','Layers':self.diff}}
        self.modern=dict(self.classic, Id=self.manifest,
                         Descriptor={'mediaType':'application/vnd.oci.image.manifest.v1+json','digest':self.manifest})
        self.cap={'MemoryLimit':True,'SwapLimit':True,'PidsLimit':True,'CPUSet':True,
                  'CpuCfsPeriod':True,'CpuCfsQuota':True,'OSType':'linux','Architecture':'x86_64',
                  'CgroupVersion':'2','MemTotal':4*1024**3}
    def test_classic_and_modern(self):
        p.verify_loaded(self.classic,self.image,'worker',True)
        p.verify_loaded(self.modern,self.image,'worker',False)
    def test_numeric_versions(self):
        self.assertLess(p.numeric_version('1.43'),(1,49))
        self.assertGreater(p.numeric_version('1.100'),(1,49))
        with self.assertRaises(SystemExit):
            p.numeric_version('v1.43')
    def test_bad_image_metadata(self):
        for change in [{'Architecture':'arm64'}, {'Variant':'v2'}, {'RepoDigests':[]},
                       {'RepoDigests':['ghcr.io/dgulan/ylreader-worker:latest']},
                       {'Id':'sha256:'+'0'*64}, {'RootFS':{'Type':'layers','Layers':self.diff[::-1]}},
                       {'Descriptor':{'mediaType':'application/vnd.oci.image.index.v1+json','digest':self.manifest}},
                       {'Descriptor':{'mediaType':'application/vnd.oci.image.manifest.v1+json','digest':self.config}}]:
            with self.subTest(change=next(iter(change))), self.assertRaises(SystemExit):
                p.verify_loaded(dict(self.classic,**change),self.image,'worker',True)
    def test_no_modern_manifest_id_on_classic(self):
        with self.assertRaises(SystemExit):
            p.verify_loaded(self.modern,self.image,'worker',True)
    def test_cpu_profiles_are_not_pids_substitutes(self):
        p.admission(self.cap,'standard',[],{0,1})
        q=dict(self.cap,CpuCfsPeriod=False,CpuCfsQuota=False)
        p.admission(self.cap,'cpuset',[0,1],{0,1})
        with self.assertRaisesRegex(SystemExit,'CpuCfs'):
            p.admission(q,'cpuset',[0,1],{0,1})
        with self.assertRaisesRegex(SystemExit,'cgroup v2'):
            p.admission(dict(self.cap,CgroupVersion='1'),'standard',[],{0,1})
        for flag in (None,False):
            for profile in ('cpuset','standard'):
                with self.subTest(flag=flag,profile=profile), self.assertRaisesRegex(SystemExit,'PidsLimit'):
                    p.admission(dict(q,PidsLimit=flag),profile,[0,1],{0,1})
        with self.assertRaisesRegex(SystemExit,'effective logical'):
            p.admission(self.cap,'cpuset',[0,2],{0,1})
        with self.assertRaisesRegex(SystemExit,'2 GiB'):
            p.admission(dict(self.cap,MemTotal=2*1024**3),'standard',[],{0,1})
    def test_unreported_or_conflicting_limits(self):
        q=copy.copy(self.cap); del q['SwapLimit']
        with self.assertRaisesRegex(SystemExit,'UNKNOWN'):
            p.admission(q,'standard',[],{0,1})
        with self.assertRaisesRegex(SystemExit,'conflicting'):
            p.admission(dict(self.cap,Warnings=['No pids support']),'standard',[],{0,1})
if __name__=='__main__':
    unittest.main(verbosity=2)
