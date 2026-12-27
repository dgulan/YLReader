#!/usr/bin/env python3
"""Verify the two local Docker/OCI archive entries and bind their distinct identities."""
import gzip,hashlib,json,pathlib,re,sys,tarfile,zlib
MANIFESTS={'application/vnd.oci.image.manifest.v1+json','application/vnd.docker.distribution.manifest.v2+json'}
INDEXES={'application/vnd.oci.image.index.v1+json','application/vnd.docker.distribution.manifest.list.v2+json'}
def require(ok,message):
    if not ok: raise ValueError(message)
def digest(x): return hashlib.sha256(x).hexdigest()
def sha(x): return 'sha256:'+digest(x)
def valid_digest(x): return isinstance(x,str) and re.fullmatch(r'sha256:[0-9a-f]{64}',x) is not None
def verify(archive,evidence):
    commit,tree,_=(evidence/'source.identity').read_text().splitlines()
    kinds=('app','worker')
    expected=[(evidence/f'{k}.tag').read_text().strip() for k in kinds]
    engine_ids=[(evidence/f'{k}.iid').read_text().strip() for k in kinds]
    require(len(set(expected))==2 and len(set(engine_ids))==2 and all(map(valid_digest,engine_ids)),'distinct engine identities required')
    with tarfile.open(archive,'r:') as t:
        rows=t.getmembers()
        require(len({i.name for i in rows})==len(rows),'duplicate archive member')
        def member(path):
            obj=t.getmember(path)
            require(obj.isfile(),'archive member not regular: '+path)
            return obj
        def read(path,limit=16*1024*1024):
            obj=member(path)
            require(obj.size<=limit,'archive metadata exceeds size bound')
            with t.extractfile(obj) as f:return f.read()
        def blob(desc,retain=True):
            h=desc['digest']
            require(valid_digest(h),'invalid OCI digest')
            p='blobs/sha256/'+h[7:];obj=member(p)
            require(obj.size==desc['size'],'OCI blob size mismatch')
            with t.extractfile(obj) as f:
                if retain:
                    require(obj.size<=16*1024*1024,'OCI metadata exceeds size bound')
                    raw=f.read()
                    require(sha(raw)==h,'OCI blob digest mismatch')
                    return raw
                require('sha256:'+hashlib.file_digest(f,'sha256').hexdigest()==h,'OCI layer digest mismatch')
        def layer_id(name):
            obj=member(name)
            with t.extractfile(obj) as f:
                magic=f.read(2);f.seek(0)
                if magic==b'\x1f\x8b':
                    with gzip.GzipFile(fileobj=f) as payload:
                        return 'sha256:'+hashlib.file_digest(payload,'sha256').hexdigest()
                return 'sha256:'+hashlib.file_digest(f,'sha256').hexdigest()
        def image_config(cfg):
            require(cfg['os']=='linux' and cfg['architecture']=='amd64','archive platform mismatch')
            require(cfg['rootfs']['type']=='layers' and isinstance(cfg['rootfs']['diff_ids'],list) and
                    all(map(valid_digest,cfg['rootfs']['diff_ids'])),'invalid archive RootFS')
            return cfg['rootfs']['diff_ids']
        def engine_layers(engine,ids,tag):
            require(engine.get('Os')=='linux' and engine.get('Architecture')=='amd64','engine platform mismatch: '+tag)
            require(engine['RootFS']['Type']=='layers' and engine['RootFS']['Layers']==ids,'engine RootFS mismatch: '+tag)
            require(tag in engine['RepoTags'] and engine['Config']['Labels']['org.opencontainers.image.revision']==commit,'engine source identity mismatch')
        def engine_row(path):
            data=json.loads(path.read_bytes())
            require(isinstance(data,list) and len(data)==1 and isinstance(data[0],dict),'engine inspect identity not unique')
            return data[0]
        docker_rows=json.loads(read('manifest.json'))
        require(isinstance(docker_rows,list) and len(docker_rows)==2,'expected two Docker image entries')
        idx_raw=read('index.json') if any(m.name=='index.json' for m in rows) else None
        index=json.loads(idx_raw) if idx_raw else {}
        by_config={};by_name={};manifest_layers={}
        for entry in index.get('manifests',[]):
            m=json.loads(blob(entry))
            require('config' in m,'nested or non-image OCI descriptor')
            for layer in m['layers']:blob(layer,False)
            cfg=json.loads(blob(m['config']));cid=m['config']['digest']
            ids=image_config(cfg)
            require(len(m['layers'])==len(ids),'OCI layer count mismatch')
            paths=['blobs/sha256/'+x['digest'][7:] for x in m['layers']]
            require(len(set(paths))==len(paths) and [layer_id(p) for p in paths]==ids,'OCI layer DiffIDs mismatch')
            require(cid not in by_config,'duplicate OCI config')
            by_config[cid]=entry['digest'];manifest_layers[cid]=paths
            annotation=entry.get('annotations',{}).get('io.containerd.image.name')
            require(annotation in expected and annotation not in by_name,'unexpected OCI image tag')
            by_name[annotation]=cid
        out=[];configs=[]
        for kind,tag,engine_id in zip(kinds,expected,engine_ids,strict=True):
            pair=[x for x in docker_rows if tag in x.get('RepoTags',[])]
            require(len(pair)==1 and pair[0]['RepoTags']==[tag],'Docker archive tag identity mismatch')
            raw=read(pair[0]['Config']);cid=sha(raw);configs.append(cid)
            require(idx_raw is None or by_name.get(tag)==cid,'Docker and OCI config mismatch')
            cfg=json.loads(raw);c=cfg['config'];ids=image_config(cfg);paths=pair[0]['Layers']
            require(isinstance(paths,list) and len(paths)==len(ids) and all(isinstance(p,str) for p in paths)
                    and len(set(paths))==len(paths),'Docker layer count or uniqueness mismatch')
            require([layer_id(p) for p in paths]==ids,'Docker layer DiffIDs mismatch')
            require(idx_raw is None or paths==manifest_layers[cid],'Docker and OCI layer path/order mismatch')
            engine=engine_row(evidence/f'{kind}-image.json')
            require(engine['Id']==engine_id,'engine ID mismatch')
            engine_layers(engine,ids,tag)
            descriptor=engine.get('Descriptor') or {}
            if not descriptor:
                require(engine_id==cid,'classic engine config digest mismatch')
            else:
                require(descriptor['digest']==engine_id,'engine descriptor digest mismatch')
                media=descriptor.get('mediaType')
                if media in MANIFESTS:
                    require(by_config.get(cid)==engine_id,'engine platform manifest mismatch')
                elif media in INDEXES:
                    require(idx_raw is not None,'OCI index missing')
                    if engine_id!=sha(idx_raw):
                        # docker save --platform produces a new aggregate index.
                        # The builder records official platform inspect by immutable index ID.
                        require((evidence/f'{kind}-platform-source.iid').read_text().strip()==engine_id,'platform inspection index source mismatch')
                        platform=engine_row(evidence/f'{kind}-platform-image.json')
                        pd=platform.get('Descriptor') or {}
                        require(pd.get('mediaType') in MANIFESTS and pd.get('digest')==platform['Id']==by_config.get(cid),'engine index/platform manifest mismatch')
                        require(platform.get('Os')=='linux' and platform.get('Architecture')=='amd64','engine platform mismatch')
                        engine_layers(platform,ids,tag)
                else:raise ValueError('unsupported engine descriptor media type')
            require(c['User']=='10001:10001','archive user mismatch')
            require(c['Labels']['org.opencontainers.image.revision']==commit and c['Labels']['org.ylreader.git.tree']==tree,'archive source labels mismatch')
            require(c['Labels']['org.ylreader.release.channel']=='local-qualification-only','archive release channel mismatch')
            out.append({'local_tag':tag,'local_engine_id':engine_id,'engine_descriptor_media_type':descriptor.get('mediaType'),'oci_config_digest_in_local_archive':cid,'oci_manifest_digest_in_local_archive':by_config.get(cid),'platform':'linux/amd64','user':c['User'],'entrypoint':c['Entrypoint'],'layers':len(ids)})
        require(len(set(configs))==2 and (idx_raw is None or set(by_config)==set(configs)),'unexpected image configs')
    with archive.open('rb') as f:archive_sha=hashlib.file_digest(f,'sha256').hexdigest()
    return {'commit':commit,'tree':tree,'archive_filename':archive.name,'archive_bytes':archive.stat().st_size,'archive_sha256':archive_sha,'local_oci_index_digest':sha(idx_raw) if idx_raw else None,'images':out,'registry_digests':'NOT_PUBLISHED_NOT_OBSERVED'}
if __name__=='__main__':
    try:
        print(json.dumps(verify(pathlib.Path(sys.argv[1]),pathlib.Path(sys.argv[2])),indent=2))
    except (OSError,ValueError,KeyError,TypeError,IndexError,AttributeError,tarfile.TarError,EOFError,zlib.error) as exc:
        raise SystemExit('REFUSE: '+str(exc)) from None
