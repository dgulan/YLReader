#!/usr/bin/env python3
"""Verify the two local Docker/OCI archive entries and bind their distinct identities."""
import hashlib,json,pathlib,sys,tarfile
archive=pathlib.Path(sys.argv[1]); evidence=pathlib.Path(sys.argv[2])
commit,tree,_=(evidence/'source.identity').read_text().splitlines()
expected=[(evidence/f'{k}.tag').read_text().strip() for k in ('app','worker')]
engine_ids=[(evidence/f'{k}.iid').read_text().strip() for k in ('app','worker')]
def digest(x): return hashlib.sha256(x).hexdigest()
with tarfile.open(archive, 'r:') as t:
    rows=t.getmembers()
    assert len({i.name for i in rows})==len(rows)
    def read(path, limit=16*1024*1024):
        obj=t.getmember(path); assert obj.isfile() and obj.size<=limit
        with t.extractfile(obj) as f:
            raw=f.read()
        return raw
    def blob(desc, retain=True):
        h=desc['digest']; assert h.startswith('sha256:') and len(h)==71
        p='blobs/sha256/'+h[7:]
        obj=t.getmember(p); assert obj.isfile() and obj.size==desc['size']
        with t.extractfile(obj) as f:
            if retain:
                assert obj.size <=16*1024*1024
                raw=f.read(); assert digest(raw)==h[7:]; return raw
            assert hashlib.file_digest(f,'sha256').hexdigest()==h[7:]
    docker_rows=json.loads(read('manifest.json'))
    idx_raw=read('index.json') if any(m.name=='index.json' for m in rows) else None
    index=json.loads(idx_raw) if idx_raw else {}
    by_config={}
    by_name={}
    for entry in index.get('manifests',[]):
        m=json.loads(blob(entry))
        if 'config' not in m:
            # Reject an unchecked multi-platform artifact.
            raise ValueError('nested or non-image OCI descriptor')
        for layer in m['layers']:blob(layer,False)
        cfg=json.loads(blob(m['config']))
        assert cfg['os']=='linux' and cfg['architecture']=='amd64'
        cid=m['config']['digest']
        assert cid not in by_config
        by_config[cid]=entry['digest']
        annotation=entry.get('annotations',{}).get('io.containerd.image.name')
        assert annotation in expected and annotation not in by_name
        by_name[annotation]=cid
    out=[]
    configs=[]
    for kind,tag,engine_id in zip(("app","worker"),expected,engine_ids,strict=True):
        pair=[x for x in docker_rows if tag in x.get('RepoTags',[])]
        assert len(pair)==1
        raw=read(pair[0]['Config']); cid='sha256:'+digest(raw)
        configs.append(cid)
        assert idx_raw is None or by_name.get(tag)==cid
        engine=json.loads((evidence/f'{kind}-image.json').read_bytes())[0]
        assert engine['Id']==engine_id and tag in engine['RepoTags']
        assert engine['Config']['Labels']['org.opencontainers.image.revision']==commit
        descriptor=engine.get('Descriptor',{}); assert not descriptor or descriptor['digest']==engine_id
        cfg=json.loads(raw); c=cfg['config']
        assert cfg['os']=='linux' and cfg['architecture']=='amd64'
        assert c['User']=='10001:10001'
        assert c['Labels']['org.opencontainers.image.revision']==commit and c['Labels']['org.ylreader.git.tree']==tree
        assert c['Labels']['org.ylreader.release.channel']=='local-qualification-only'
        out.append({'local_tag':tag,'local_engine_id':engine_id,'engine_descriptor_media_type':descriptor.get('mediaType'),'oci_config_digest_in_local_archive':cid,'oci_manifest_digest_in_local_archive':by_config.get(cid),'platform':'linux/amd64','user':c['User'],'entrypoint':c['Entrypoint'],'layers':len(cfg['rootfs']['diff_ids'])})
    assert len(docker_rows)==2 and (idx_raw is None or set(by_config)==set(configs))
with archive.open('rb') as f: sha=hashlib.file_digest(f,'sha256').hexdigest()
print(json.dumps({'commit':commit,'tree':tree,'archive_filename':archive.name,'archive_bytes':archive.stat().st_size,'archive_sha256':sha,'local_oci_index_digest':'sha256:'+digest(idx_raw) if idx_raw else None,'images':out,'registry_digests':'NOT_PUBLISHED_NOT_OBSERVED'},indent=2))
