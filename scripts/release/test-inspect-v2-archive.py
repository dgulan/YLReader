#!/usr/bin/env python3
"""Synthetic offline archive identity checks; no Docker build or registry."""
import gzip,hashlib,io,json,os,pathlib,subprocess,sys,tarfile,tempfile,unittest
ROOT=pathlib.Path(__file__).resolve().parents[2]
INSPECT=ROOT/'scripts/release/inspect-v2-archive.py'
def sha(b):return 'sha256:'+hashlib.sha256(b).hexdigest()
def j(x):return json.dumps(x,separators=(',',':')).encode()
def tar_bytes(files):
    f=io.BytesIO()
    with tarfile.open(fileobj=f,mode='w') as t:
        for n,b in files.items():
            i=tarfile.TarInfo(n); i.size=len(b); t.addfile(i,io.BytesIO(b))
    return f.getvalue()
class AuditArchive(unittest.TestCase):
    def fixture(self,oci=False,malformed=None,engine_bad=False,index_engine=False):
        d=tempfile.TemporaryDirectory();self.addCleanup(d.cleanup);p=pathlib.Path(d.name)
        commit='a'*40;tree='b'*40
        (p/'source.identity').write_text(commit+'\n'+tree+'\n2\n')
        files={};rows=[];entries=[]
        def blob(raw,media):
            h=sha(raw);files['blobs/sha256/'+h[7:]]=raw
            return {'digest':h,'size':len(raw),'mediaType':media}
        for kind in ('app','worker'):
            tag='fixture/'+kind+':local'
            layers=[tar_bytes({kind+str(i):b'synthetic'+bytes([i])}) for i in range(2 if kind=='app' else 1)]
            ids=list(map(sha,layers))
            cfg={'os':'linux','architecture':'amd64','config':{'User':'10001:10001','Entrypoint':['/fixture'],'Labels':{'org.opencontainers.image.revision':commit,'org.ylreader.git.tree':tree,'org.ylreader.release.channel':'local-qualification-only'}},'rootfs':{'type':'layers','diff_ids':ids}}
            c=j(cfg);cid=sha(c)
            if oci:
                config=blob(c,'application/vnd.oci.image.config.v1+json')
                descs=[blob(gzip.compress(b,mtime=0),'application/vnd.oci.image.layer.v1.tar+gzip') for b in layers]
                md=blob(j({'schemaVersion':2,'config':config,'layers':descs}),'application/vnd.oci.image.manifest.v1+json')
                entries.append(md|{'annotations':{'io.containerd.image.name':tag}})
                paths=['blobs/sha256/'+x['digest'][7:] for x in descs];conf='blobs/sha256/'+cid[7:]
                eid=md['digest']
            else:
                conf=kind+'.json';files[conf]=c;paths=[kind+str(i)+'/layer.tar' for i in range(len(layers))]
                files.update(zip(paths,layers));eid=cid
            row={'Config':conf,'RepoTags':[tag],'Layers':paths.copy()}
            if kind=='app':
                if malformed=='missing': del files[paths[0]]
                if malformed=='wrong_order': row['Layers'].reverse()
                if malformed=='duplicate': row['Layers'][1]=row['Layers'][0]
                if malformed=='short': row['Layers'].pop()
                if malformed=='tamper': files[paths[0]]=b'changed'
            rows.append(row)
            if engine_bad and kind=='app':eid='sha256:'+'9'*64
            engine={'Id':eid,'Os':'linux','Architecture':'amd64','RepoTags':[tag],'Config':cfg['config'],'RootFS':{'Type':'layers','Layers':ids}}
            if oci:engine['Descriptor']={'digest':eid,'mediaType':md['mediaType']}
            if index_engine:
                platform=engine.copy()
                eid=sha(j({'schemaVersion':2,'manifests':[md]}))
                engine.update(Id=eid,Descriptor={'digest':eid,'mediaType':'application/vnd.oci.image.index.v1+json'})
                (p/(kind+'-platform-image.json')).write_text(json.dumps([platform]))
                (p/(kind+'-platform-source.iid')).write_text(eid)
            (p/(kind+'.tag')).write_text(tag);(p/(kind+'.iid')).write_text(eid);(p/(kind+'-image.json')).write_text(json.dumps([engine]))
        files['manifest.json']=j(rows)
        if oci:files['index.json']=j({'schemaVersion':2,'manifests':entries})
        a=p/'fixture.tar';a.write_bytes(tar_bytes(files))
        return a,p
    def run_verify(self,a,p,optimized=False):
        return subprocess.run([sys.executable,*(['-O'] if optimized else []),str(INSPECT),str(a),str(p)],capture_output=True,text=True,timeout=20)
    def test_p1_3_missing_layers(self):
        for bad in ('missing','wrong_order','duplicate','short','tamper'):
            with self.subTest(bad=bad):
                a,p=self.fixture(malformed=bad);self.assertNotEqual(self.run_verify(a,p).returncode,0)
    def test_p1_4_mismatched_identity(self):
        for oci in (False,True):
            with self.subTest(oci=oci):
                a,p=self.fixture(oci,engine_bad=True);self.assertNotEqual(self.run_verify(a,p).returncode,0)
    def test_p1_5_optimized_fail_closed(self):
        a,p=self.fixture(True,malformed='tamper')
        self.assertNotEqual(self.run_verify(a,p).returncode,0)
        self.assertNotEqual(self.run_verify(a,p,True).returncode,0)
    def test_valid_classic_and_oci(self):
        for oci in (False,True):
            for optimize in (False,True):
                with self.subTest(oci=oci,optimize=optimize):
                    a,p=self.fixture(oci);r=self.run_verify(a,p,optimize);self.assertEqual(r.returncode,0,r.stderr)
                    self.assertEqual(len(json.loads(r.stdout)['images']),2)
    def test_engine_index_platform_chain(self):
        a,p=self.fixture(True,index_engine=True)
        self.assertEqual(self.run_verify(a,p).returncode,0)
        source=p/'app-platform-source.iid'
        original=source.read_text();source.write_text('sha256:'+'3'*64)
        self.assertNotEqual(self.run_verify(a,p).returncode,0)
        source.write_text(original)
        f=p/'app-platform-image.json'
        platform=json.loads(f.read_text()); platform[0]['Id']='sha256:'+'4'*64
        f.write_text(json.dumps(platform))
        self.assertNotEqual(self.run_verify(a,p).returncode,0)
    def test_rootfs_mismatch(self):
        for oci in (False,True):
            a,p=self.fixture(oci)
            f=p/'app-image.json'; engine=json.loads(f.read_text());engine[0]['RootFS']['Layers'].reverse()
            f.write_text(json.dumps(engine))
            self.assertNotEqual(self.run_verify(a,p).returncode,0)
    def test_p2_2_source_snapshot_paths(self):
        # Execute only the three checked input/evidence commands from the real
        # build entry point, with genuine Git archive and deliberately changed worktree.
        script=pathlib.Path(os.environ.get('AUDIT_SNAPSHOT_TEST_SCRIPT',ROOT/'scripts/release/build-v2-offline.sh')).read_text()
        lines=[line for line in script.splitlines() if 'locks-and-api.sha256' in line or ('cp ' in line and '/Dockerfile.v2.' in line)]
        self.assertEqual(len(lines),3)
        lockfiles=('backend/go.mod','backend/go.sum','frontend/package.json','frontend/package-lock.json','docs/openapi-v2-candidate.yaml','backend/internal/api/browsercontract/generated.gen.go','frontend/src/api/schemaV2.d.ts')
        inputs=lockfiles+('scripts/release/Dockerfile.v2.app','scripts/release/Dockerfile.v2.worker')
        with tempfile.TemporaryDirectory() as tmp:
            base=pathlib.Path(tmp);repo=base/'repo';snapshot=base/'snapshot';out=base/'out'
            for p in (repo,snapshot,out/'evidence',out/'context-app',out/'context-worker'):p.mkdir(parents=True)
            def run(*args,**kw):return subprocess.run(args,cwd=repo,check=True,capture_output=True,**kw)
            run('git','init','-q')
            for n in inputs:
                f=repo/n;f.parent.mkdir(parents=True,exist_ok=True);f.write_bytes(('frozen:'+n).encode())
            run('git','add','.')
            run('git','-c','user.name=fixture','-c','user.email=fixture@invalid','commit','-qm','fixture')
            archive=run('git','archive','HEAD').stdout
            with tarfile.open(fileobj=io.BytesIO(archive)) as t:t.extractall(snapshot,filter='data')
            for n in inputs:(repo/n).write_bytes(('changed:'+n).encode())
            run('bash','-ec','\n'.join(lines),env=os.environ|{'T':str(snapshot),'E':str(out)})
            expected=''.join(digest[7:]+'  '+n+'\n' for n in lockfiles for digest in [sha((snapshot/n).read_bytes())])
            self.assertEqual((out/'evidence/locks-and-api.sha256').read_text(),expected)
            for kind in ('app','worker'):
                self.assertEqual((out/f'context-{kind}/Dockerfile').read_bytes(),(snapshot/f'scripts/release/Dockerfile.v2.{kind}').read_bytes())
if __name__=='__main__':unittest.main(verbosity=2)
