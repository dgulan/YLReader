#!/usr/bin/env python3
"""YLReader RC.1 V2 upgrade. Standard library, local Docker, existing Format 2 CLI."""
import argparse
import fcntl
import hashlib
import http.cookiejar
import http.client
import ipaddress
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import socket
import ssl
import stat
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid

from upgrade_contract import (Refuse,TABLES,business,dependency,digest,implicit_permission_mount,
                              mounts,ongoing,one_shot,report,require,snapshot,stable,table_counts,true_uuid)

ROOT=Path(__file__).resolve().parent
D=['/usr/bin/docker','--host','unix:///var/run/docker.sock']
FIXED=json.loads((ROOT/'RC1-IDENTITIES.json').read_text())['images']
APP=FIXED['app']['ref']; PG=FIXED['pg']['ref']
CANDIDATE=json.loads((ROOT/'APP-ARCHIVE-IDENTITY.json').read_text())
R1=json.loads((ROOT/'R1-APP-IDENTITY.json').read_text())
F6=json.loads((ROOT/'F6-SOURCE-APP-IDENTITY.json').read_text())
A21=json.loads((ROOT/'A21-SOURCE-APP-IDENTITY.json').read_text())
EGRESS_OPTS={'com.docker.network.bridge.enable_ip_masquerade':'true',
 'com.docker.network.bridge.enable_icc':'false','com.docker.network.bridge.gateway_mode_ipv4':'nat'}
SINGLE=('permissions','migrate')
ALWAYS=('pg','valkey','worker1','worker2')
ROLE={'app':'app','migrate':'app','pg':'pg','permissions':'pg','valkey':'valkey','worker1':'worker','worker2':'worker'}
PROJECT=re.compile(r'^[a-z][a-z0-9-]{2,35}$')
def out(x):
    print(stable(x),flush=True)

def run(args, label, extra=None, timeout=120):
    env={'PATH':'/usr/bin:/bin','LANG':'C.UTF-8','HOME':os.environ.get('HOME','/root'),'COMPOSE_DISABLE_ENV_FILE':'1'}
    env.update(extra or {})
    try:r=subprocess.run(args,stdin=subprocess.DEVNULL,capture_output=True,env=env,timeout=timeout,check=False)
    except (OSError,subprocess.TimeoutExpired): raise Refuse(label+' unavailable or timed out') from None
    require(r.returncode==0,label+' failed (exit %d)'%r.returncode)
    return r.stdout

def docker(*args, label='Docker command',extra=None,timeout=120):
    return run(D+list(args),label,extra,timeout)
def as_json(raw):
    def unique(pairs):
        out={}
        for k,v in pairs:
            require(k not in out,'repeated JSON key')
            out[k]=v
        return out
    try:return json.loads(raw,object_pairs_hook=unique)
    except (ValueError,UnicodeError):raise Refuse('noncanonical command or state JSON') from None
def file(path, private=False):
    p=Path(path)
    require(p.is_absolute() and p.is_file() and p.resolve()==p,'files must be canonical local paths, no symlink')
    s=p.stat()
    require(s.st_uid in (0,os.geteuid()) and not s.st_mode & (0o077 if private else 0o022),'unsafe configuration or credential file permissions')
    return p
def sha_file(p):
    h=hashlib.sha256()
    with p.open('rb') as f:
        for b in iter(lambda:f.read(1048576),b''):h.update(b)
    return h.hexdigest()
def atomic(path,data):
    path=Path(path)
    f=tempfile.NamedTemporaryFile(dir=path.parent,delete=False)
    temp=Path(f.name)
    try:
        with f:
            f.write(data);f.flush();os.fsync(f.fileno())
        os.replace(temp,path)
        fd=os.open(path.parent,os.O_RDONLY);os.fsync(fd);os.close(fd)
    finally:
        if temp.exists():temp.unlink()
def wrap(cmd):
    return [str(x) for x in cmd]
def version(v):
    m=re.fullmatch(r'v?(\d+)\.(\d+)(?:\.(\d+))?(?:[-+].*)?',v)
    require(m,'unknown Docker version')
    return tuple(int(x or 0) for x in m.groups())
def inspect(kind,name,optional=False):
    listing={'image':('image','ls','-q','--filter','reference='+name),
             'container':('container','ls','-aq','--filter','name=^/'+name+'$'),
             'volume':('volume','ls','-q','--filter','name=^'+name+'$')}
    if optional and not docker(*listing[kind]).strip():return None
    x=as_json(docker(kind,'inspect',name,label=kind+' inspect'))
    require(isinstance(x,list) and len(x)==1,'ambiguous '+kind)
    return x[0]
def app_image(ref,binding,existing=False):
    img=inspect('image',ref,existing)
    if img is None:return None
    require(img.get('Os')=='linux' and img.get('Architecture')=='amd64' and img.get('RootFS',{}).get('Layers')==binding['ordered_diff_ids'],'candidate layer/platform mismatch')
    ids=[binding['config_digest'],*binding['platform_manifest_digests']]
    require(img.get('Id') in ids,'candidate image ID mismatch')
    d=img.get('Descriptor')
    if d is not None:require(d.get('digest') in binding['platform_manifest_digests'],'candidate platform descriptor mismatch')
    return img['Id']
def pinned(role):
    r=FIXED[role]; ref=r['ref']; im=inspect('image',ref)
    require(im.get('Os')=='linux' and im.get('Architecture')=='amd64' and im.get('RootFS',{}).get('Layers')==r['diff_ids'],'fixed image platform or DiffID mismatch')
    desc=im.get('Descriptor')
    require(im.get('Id') in (r['config_digest'],r['platform_manifest']) and
            (desc is None or desc.get('digest')==r['platform_manifest']),'fixed image descriptor mismatch')
    aliases={ref}
    if ref.startswith('docker.io/'):aliases.add(ref[len('docker.io/'):])
    if ref.startswith('docker.io/library/'):aliases.add(ref[len('docker.io/library/'):])
    require(aliases.intersection(im.get('RepoDigests') or []),'fixed image repo digest mismatch')
    return im
def keyproof(path):
    s=path.stat();require(s.st_size==CANDIDATE['bytes'] and 'sha256:'+sha_file(path)==CANDIDATE['archive_sha256'],'App archive byte count or SHA256 mismatch')
def sql_body():
    # One snapshot, fixed table names only. Retain no hash or row contents in stdout.
    fields=[]
    for table in TABLES:
        data="to_jsonb(x)"
        # Order by stable per-row digest, so row order/storage is immaterial.
        fields.extend(("'%s'"%table,"(SELECT jsonb_build_array(count(*),md5(COALESCE(string_agg(h,'' ORDER BY h),''))) FROM (SELECT md5(("+data+")::text) AS h FROM public."+table+" x) t)"))
    return ("BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY; SET LOCAL statement_timeout='30s'; "
            "SELECT jsonb_build_object('instance',instance_id,'family',schema_family,'pending',restore_pending,"
            "'schema',(SELECT jsonb_agg(to_jsonb(s) ORDER BY version) FROM (SELECT version FROM schema_migrations) s),"
            "'sessions',(SELECT count(*) FROM browser_sessions),'jobs',(SELECT count(*) FROM jobs),"
            "'active',(SELECT count(*) FROM jobs WHERE status IN ('queued','running')), 'stable_users',(SELECT md5(COALESCE(string_agg(h,'' ORDER BY h),'')) FROM (SELECT md5((to_jsonb(u)-'last_login_at'-'updated_at')::text) AS h FROM public.users u) t), 'tables',jsonb_build_object("
            +','.join(fields)+")) FROM product_database_identity WHERE singleton; COMMIT;")
def sql_snapshot(project):
    raw=docker('exec',project+'-pg-1','psql','-XqAt','-v','ON_ERROR_STOP=1','-U','bootstrap','-d','ylreader_v2','-c',sql_body(),label='read-only 11-table snapshot')
    return snapshot(as_json(raw))
def read_book_witness(project, user_id, books):
    """Use the owned PostgreSQL snapshot for kind/catalog; never fetch online TOC."""
    require(true_uuid(user_id) and isinstance(books,list) and len(books)<=16,
            'invalid account or book witness')
    ids=[]
    for book in books:
        require(isinstance(book,dict) and true_uuid(book.get('id')) and book.get('kind') in ('local','online'),
                'version 2 witness books require id and explicit local/online kind')
        ids.append(book['id'])
    require(len(set(ids))==len(ids),'duplicate book witnesses')
    # All interpolated values pass the exact canonical UUID gate above. The
    # transaction is read-only. Do not read URL values or print row contents.
    selected=','.join("'%s'::uuid"%item for item in ids)
    selected_sql=('AND b.id IN ('+selected+')') if selected else 'AND false'
    sql="""BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY; SET LOCAL statement_timeout='12s';
    SELECT jsonb_build_object('counts',jsonb_build_object(
      'local',count(*) FILTER(WHERE b.book_type='local'),
      'online',count(*) FILTER(WHERE b.book_type='online')),
      'books',COALESCE(jsonb_agg(jsonb_build_object('id',b.id,'kind',b.book_type,
        'name',b.name,'author',b.author,'active_source_id',b.active_source_id,
        'total_chapters',b.total_chapters,
        'mapping_count',(SELECT count(*) FROM public.book_source_mappings m WHERE m.book_id=b.id),
        'catalog_count',(SELECT count(*) FROM public.chapters c WHERE c.book_id=b.id),
        'catalog_digest',(SELECT md5(COALESCE(string_agg(
          md5((to_jsonb(c)-'created_at'-'updated_at')::text),'' ORDER BY c.id),''))
          FROM public.chapters c WHERE c.book_id=b.id),
        'mapping_digest',(SELECT md5(COALESCE(string_agg(
          md5((to_jsonb(m)-'created_at'-'updated_at')::text),'' ORDER BY m.id),''))
          FROM public.book_source_mappings m WHERE m.book_id=b.id)
      )) FILTER (WHERE true """+selected_sql+"""),'[]'::jsonb))
      FROM public.books b WHERE b.user_id='"""+user_id+"""'::uuid; COMMIT;"""
    return as_json(docker('exec',project+'-pg-1','psql','-XqAt','-v','ON_ERROR_STOP=1',
                         '-U','bootstrap','-d','ylreader_v2','-c',sql,label='owned read-only book witness'))

def matched_witness(books, proof):
    counts=proof['counts']
    rows={book['id']:book for book in proof['books']}
    require(len(rows)==len(books)==min(16,sum(counts.values())),
            'book witness incomplete, missing, or not owned by this account')
    require({x['kind'] for x in rows.values()}=={k for k,n in counts.items() if n},
            'book witness must include every present book kind')
    for item in books:
        row=rows.get(item['id'])
        require(row is not None and row['kind']==item['kind'],'database book kind or owner differs')
    return rows

def compose(project,env,files):
    cmd=D+['compose','--project-name',project,'--env-file',str(env)]
    for f in files:cmd+=['-f',str(f)]
    return cmd
def collect(project,typ):
    if typ=='container':args=('container','ls','-aq','--no-trunc','--filter','label=com.docker.compose.project='+project)
    else:args=(typ,'ls','-q','--filter','label=com.docker.compose.project='+project)
    return docker(*args).decode().split()
def service(project,name):
    i=inspect('container',project+'-'+name+'-1')
    l=i['Config']['Labels']
    require(l.get('com.docker.compose.project')==project and l.get('com.docker.compose.service')==name,'service/project identity mismatch')
    return i
def filter_output_status(project,names):
    return {n:{'status':service(project,n)['State']['Status'],
               'health':(service(project,n)['State'].get('Health') or {}).get('Status'),
               'exit':service(project,n)['State']['ExitCode']} for n in names}

class LoginRetry(Refuse):
    def __init__(self,seconds):
        super().__init__('bounded login refused after controlled retry')
        self.seconds=seconds

class Upgrade:
    def __init__(self, cfg_path):
        self.cfg_path=file(cfg_path,True)
        self.cfg=as_json(self.cfg_path.read_bytes())
        need={'source_project','source_env','source_files','source_url','source_ca','expected_instance',
              'target_project','target_subnet','target_port','candidate_tar','verification_file','state_dir',
              'public_url','public_ca','public_bind'}
        require(isinstance(self.cfg,dict) and set(self.cfg)==need,'configuration keys did not match template')
        self.src=self.cfg['source_project'];self.dst=self.cfg['target_project']
        require(isinstance(self.src,str) and isinstance(self.dst,str) and PROJECT.fullmatch(self.src) and PROJECT.fullmatch(self.dst) and self.src!=self.dst,'unsafe or ambiguous project names')
        self.origin=self.cfg['source_url'];u=urllib.parse.urlsplit(self.origin)
        require(u.scheme=='https' and u.hostname and u.netloc and not (u.path or u.query or u.fragment or u.username or u.password) and u.port,'exact HTTPS origin with explicit port is required')
        self.ca=file(self.cfg['source_ca'])
        self.public=self.cfg['public_url']; self.public_ca=file(self.cfg['public_ca'])
        self.public_bind=self.cfg['public_bind']
        pu=urllib.parse.urlsplit(self.public)
        host=ipaddress.IPv4Address(pu.hostname or '')
        bind=ipaddress.IPv4Address(self.public_bind)
        local=ipaddress.IPv4Address(u.hostname)
        require(pu.port and self.public==f'https://{host}:{pu.port}' and self.public!=self.origin and
                ((host.is_loopback and bind.is_loopback and local.is_loopback) or
                 (host.is_global and not host.is_multicast and pu.port==8513 and bind==local and
                  any(local in ipaddress.ip_network(n) for n in ('10.0.0.0/8','172.16.0.0/12','192.168.0.0/16')))),
                'public HTTPS must have the approved IP SAN and exact private binding, or all-loopback isolation')
        self.expected=self.cfg['expected_instance']
        require(true_uuid(self.expected),'expected source database identity is required')
        self.env=file(self.cfg['source_env'],True)
        require(isinstance(self.cfg['source_files'],list) and 1<=len(self.cfg['source_files'])<=9,'ordered source Compose files required')
        self.files=[file(p) for p in self.cfg['source_files']]
        self.s_cmd=compose(self.src,self.env,self.files)
        self.here=Path(self.cfg['state_dir'])
        require(self.here.is_absolute() and self.here.is_dir() and self.here.resolve()==self.here and self.here.stat().st_uid==os.geteuid() and stat.S_IMODE(self.here.stat().st_mode)==0o700,'state must be an existing private owned 0700 directory')
        self.state_path=self.here/'state.json';self.proof=self.here/'receipt.jsonl'
        self.tar=file(self.cfg['candidate_tar']);self.verify_path=file(self.cfg['verification_file'],True)
        self.net=ipaddress.ip_network(self.cfg['target_subnet'])
        self.port=self.cfg['target_port']
        require(self.net.version==4 and self.net.prefixlen==24 and any(self.net.subnet_of(ipaddress.ip_network(x)) for x in ('10.0.0.0/8','172.16.0.0/12','192.168.0.0/16')),'target requires an unused RFC1918 /24')
        require(type(self.port) is int and 1024<=self.port<65536 and self.port not in (u.port,pu.port),'target port must be independent')
        self.s_render=as_json(run(self.s_cmd+['config','--format','json'],'source Compose render'))
        self.source_shape=digest(self.s_render)
        self.original_ref=self.s_render['services']['app']['image']
        require(self.original_ref==F6['local_tag'],'only the frozen F6 dual-HTTPS source is qualified by this package')
        self.egress='source_egress' in self.s_render.get('networks',{})
        require(self.egress,'the existing App-only source-egress profile is required')
        require(len(set(self.files))==len(self.files),'duplicate source Compose files')
        self.validate_public_tls()
        self.identity=digest({'cfg':self.cfg,'compose':[(str(f),sha_file(f)) for f in self.files],
            'tls':self.tls_facts(),'env':sha_file(self.env),'package':sha_file(ROOT/'SHA256SUMS')})
        self.state=as_json(file(self.state_path,True).read_bytes()) if self.state_path.exists() else {}
        if self.state: require(self.state.get('config')==self.identity,'configuration changed; current state cannot be reused')

    def log(self,label,**others):
        row={'event':label,'utc':time.strftime('%Y-%m-%dT%H:%M:%SZ',time.gmtime()),**others}
        with self.proof.open('a') as f:f.write(stable(row)+'\n')
        out(row)
    def stage(self,phase,**kw):
        self.state.update(kw);self.state.update(config=self.identity,phase=phase)
        atomic(self.state_path,(stable(self.state)+'\n').encode())
        self.log(phase)
    def phase(self,*wanted):
        require(self.state.get('phase','new') in wanted,'operation not available in current state; see status, preserve resources')
    def confirm(self,v):
        require(v==self.expected,'explicit expected source UUID required to write')
    def image_map(self):
        return {k:pinned(k) for k in FIXED}
    def get(self,project,name):
        return service(project,name)
    def original_id(self):
        return app_image(self.original_ref,F6)
    def port_rows(self):
        lan=urllib.parse.urlsplit(self.origin)
        pub=urllib.parse.urlsplit(self.public)
        return {8443:(lan.hostname,str(lan.port)),9443:(self.public_bind,str(pub.port))}
    def tls_paths(self):
        m={x['target']:Path(x['source']) for x in self.s_render['services']['app']['volumes'] if x['type']=='bind'}
        require(set(m)=={'/tls','/tls-f5/leaf.pem','/tls-f5/key.pem','/tls-f5/ca.pem'},'unexpected TLS mount set')
        return {**{x:m['/tls']/x for x in ('ca.pem','fullchain.pem','key.pem')},
                'public leaf':m['/tls-f5/leaf.pem'],'public key':m['/tls-f5/key.pem'],'public ca':m['/tls-f5/ca.pem']}
    def tls_facts(self):
        return {n:sha_file(p) for n,p in self.tls_paths().items()}
    def validate_public_tls(self):
        p=self.tls_paths()
        require(sha_file(p['public ca'])==sha_file(self.public_ca) and sha_file(p['ca.pem'])==sha_file(self.ca),
                'mounted and configured HTTPS trust anchors differ')
        for n,path in p.items():
            require(path.is_absolute() and path.resolve(strict=True)==path and path.is_file() and
                    not path.stat().st_mode & (0o037 if 'key' in n else 0o022),'invalid TLS path or file mode')
        host=urllib.parse.urlsplit(self.public).hostname
        run(['/usr/bin/openssl','verify','-purpose','sslserver','-verify_ip',host,'-CAfile',str(self.public_ca),
             '-untrusted',str(p['public leaf']),str(p['public leaf'])],'public IP SAN and HTTPS chain')
        run(['/usr/bin/openssl','x509','-in',str(p['public leaf']),'-checkend','3600','-noout'],'public certificate expiry check')
        require(run(['/usr/bin/openssl','x509','-in',str(p['public leaf']),'-pubkey','-noout'],'public certificate key read')
                ==run(['/usr/bin/openssl','pkey','-in',str(p['public key']),'-pubout'],'public private key match'),
                'public certificate/key mismatch')
    def source_once(self):
        ids={}
        for name in SINGLE:
            v=self.get(self.src,name)
            require(one_shot(v) and v['Image']==pinned(ROLE[name])['Id'],'original one-shot identity differs: '+name)
            ids[name]={'id':v['Id'],'image':v['Image'],'mounts':mounts(v['Mounts'])}
        return ids
    def read_acl(self):
        sql="""BEGIN READ ONLY; SELECT jsonb_build_object(
           'username',has_column_privilege('ylreader_app','public.users','username','UPDATE'),
           'role',has_column_privilege('ylreader_app','public.users','role','UPDATE'),
           'table_update',has_table_privilege('ylreader_app','public.users','UPDATE'),
           'username_acl',(SELECT COALESCE(jsonb_agg(jsonb_build_array(grantor,grantee,privilege_type,is_grantable)
               ORDER BY grantor,grantee,privilege_type,is_grantable),'[]') FROM pg_attribute a
               CROSS JOIN LATERAL aclexplode(a.attacl) WHERE a.attrelid='public.users'::regclass AND a.attname='username'),
           'app_oid','ylreader_app'::regrole::oid,
           'migrator_oid','ylreader_migrator'::regrole::oid,
           'other_acl',(SELECT md5(string_agg(a.attname||coalesce(a.attacl::text,''),',' ORDER BY a.attnum))
               FROM pg_attribute a WHERE a.attrelid='public.users'::regclass AND a.attnum>0 AND a.attname<>'username'),
           'ledger',(SELECT md5(string_agg((to_jsonb(m)-'applied_at')::text,',' ORDER BY m.version)) FROM schema_migrations m));
           COMMIT;"""
        acl=as_json(docker('exec',self.src+'-pg-1','psql','-XqAt','-v','ON_ERROR_STOP=1','-U','bootstrap','-d','ylreader_v2','-c',sql,
                           label='read-only SQL username ACL and migration ledger'))
        require(acl['role'] is False and acl['table_update'] is False,'unsafe App role or table-wide grant')
        return acl
    def check_source_acl(self, observed=None):
        acl=self.read_acl() if observed is None else observed
        require(acl['username'] is True and acl['username_acl']==[[acl['migrator_oid'],acl['app_oid'],'UPDATE',False]],
                'existing F6 username-only grant does not match; no permission changes attempted')
        if 'original_acl' in self.state:
            require(acl==self.state['original_acl'],'source ACL or migration ledger changed; preserve evidence')
        return acl

    def license(self,r):
        require(set(r['services'])==set(ROLE),'unexpected service set')
        for n,s in r['services'].items():
            require(s.get('pull_policy')=='never' and not s.get('build') and not s.get('privileged') and s.get('network_mode')!='host','unsafe Compose service policy')
            require(s.get('image')==(self.original_ref if n=='app' else FIXED[ROLE[n]]['ref']),'unexpected original image for '+n)
            require(n=='app' or not s.get('ports'),'unexpected published dependency port')
        require(r['networks']['private'].get('internal') is True and not r['networks']['private'].get('external'),'private DB network required')
        require(set(r['networks'])==({'private','loopback_edge','source_egress'} if self.egress else {'private','loopback_edge'}),'unexpected Compose networks')
        for n,s in r['services'].items():
            keys=set(s.get('networks') or {})
            want=({'private','loopback_edge'}|({'source_egress'} if self.egress else set())) if n=='app' else ({'private'} if n in ('pg','valkey','migrate') else set())
            require(keys==want,'unexpected service network membership: '+n)
        if self.egress:
            installed=r['networks']['source_egress']
            require(not installed.get('external') and not installed.get('internal') and not installed.get('enable_ipv6') and installed.get('driver')=='bridge' and installed.get('driver_opts')==EGRESS_OPTS
                    and installed.get('name')==self.src+'_source_egress' and not installed.get('ipam'),'unqualified source-egress profile')
            net=r['services']['app']['networks']
            require(all((net[k] or {}).get('gw_priority',0)==v for k,v in (('private',-1),('loopback_edge',0),('source_egress',100))), 'unqualified egress priorities')
        edge=r['networks']['loopback_edge'].get('driver_opts') or {}
        require(edge.get('com.docker.network.bridge.enable_ip_masquerade')=='false','existing ingress edge is not default-closed')
        a=r['services']['app']
        ports=a.get('ports') or []
        require(len(ports)==2 and {x['target']:(x.get('host_ip'),str(x.get('published'))) for x in ports}==self.port_rows()
                and all(x.get('protocol') in (None,'tcp') for x in ports),'exact dual HTTPS bindings required')
        e=a.get('environment') or {}
        require({k:v for k,v in e.items() if k.startswith('YLREADER_V2_PUBLIC_')}=={
          'YLREADER_V2_PUBLIC_ORIGIN':self.public,'YLREADER_V2_PUBLIC_PORT':'9443','YLREADER_V2_PUBLIC_TLS_CERT':'/tls-f5/leaf.pem',
          'YLREADER_V2_PUBLIC_TLS_KEY':'/tls-f5/key.pem','YLREADER_V2_PUBLIC_TLS_CA':'/tls-f5/ca.pem'}
          and e.get('YLREADER_V2_ORIGIN')==self.origin,'two exact HTTPS origins and public TLS paths required')
        require(all((s.get('labels') or {}).get('com.centurylinklabs.watchtower.enable')=='false'
                    for s in r['services'].values()),'all original services must remain excluded from Watchtower')
        allowed={'/store','/tls','/tls-f5/leaf.pem','/tls-f5/key.pem','/tls-f5/ca.pem','/run/worker-1','/run/worker-2'}
        require({m['target'] for m in a['volumes']}==allowed and len(a['volumes'])==len(allowed)
                and all(v.get('read_only') for v in a['volumes'] if v['target']!='/store'),'unexpected App mounts')
        for n in ('worker1','worker2'): self.worker_contract(r['services'][n],n,False)
    def worker_contract(self,w,n,runtime):
        if runtime:
            h=w['HostConfig'];s=w['Config']
            m=mounts(w['Mounts'])
            nets=w['NetworkSettings']['Networks'] or {}
            none=nets.get('none') or {}
            require(h['NetworkMode']=='none' and set(nets)<={'none'} and not any(none.get(k) for k in ('IPAddress','GlobalIPv6Address','Gateway','IPv6Gateway')) and s['User']=='10001:10001'
                    and h['ReadonlyRootfs'] and not h['Privileged'] and h['PidsLimit']==64 and h['Memory']==268435456
                    and h['MemorySwap']==268435456 and h['NanoCpus']==1000000000 and 'ALL' in h['CapDrop']
                    and 'no-new-privileges:true' in h['SecurityOpt'] and set(m)=={'/ipc'}
                    and m['/ipc'].get('Name')==w['Config']['Labels']['com.docker.compose.project']+'_ipc'+n[-1],'actual Worker isolation mismatch')
        else:
            require(w.get('network_mode')=='none' and w.get('read_only') and w.get('user')=='10001:10001'
                    and int(w.get('pids_limit',0))==64 and int(w.get('mem_limit',0))==268435456
                    and int(w.get('memswap_limit',0))==268435456 and float(w.get('cpus',0))==1,'Worker resource contract mismatch')
    def host(self,probe=False):
        require(os.geteuid()==0,'local host administrator required')
        require(not any(k in os.environ for k in ('DOCKER_HOST','DOCKER_CONTEXT','DOCKER_API_VERSION','DOCKER_CONFIG','COMPOSE_FILE','COMPOSE_PROJECT_NAME','COMPOSE_PROFILES')),'unset Docker/Compose overrides')
        s=Path('/var/run/docker.sock').resolve(strict=True)
        require(s.is_socket() and s.stat().st_uid==0 and not s.stat().st_mode&0o002,'not a trusted local Docker socket')
        require(version(docker('version','--format','{{.Server.Version}}').decode().strip()) >= (28,0,0),'Engine 28+ required')
        require(version(docker('compose','version','--short').decode().strip()) >= (2,33,1),'Compose 2.33.1+ required')
        require(shutil.disk_usage('/').free>=5*1024**3 and shutil.disk_usage(self.here).free>=13*1024**3
                and os.statvfs(self.here).f_favail>=100000,'space/inode gate failed')
        require(int(re.search(r'^MemAvailable:\s+(\d+)',Path('/proc/meminfo').read_text(),re.M).group(1))>=2*1024*1024,'physical memory headroom gate failed')
        info=as_json(docker('info','--format','{{json .}}'))
        require(info.get('CgroupVersion')=='2' and all(info.get(k) is True for k in ('MemoryLimit','SwapLimit','PidsLimit','CpuCfsQuota','CpuCfsPeriod')),'required cgroup controls missing')
        self.license(self.s_render)
        keyproof(self.tar)
        self.original_id()
        root=Path(info['DockerRootDir'])
        require(root.is_absolute() and root.is_dir() and shutil.disk_usage(root).free>=5*1024**3 and os.statvfs(root).f_favail>=100000,'Docker data directory space/inodes insufficient')
        bootstrap=file(str(ROOT/'bootstrap-postgres.sh'))
        require(stat.S_IMODE(bootstrap.stat().st_mode)==0o644,'verified PostgreSQL bootstrap requires exactly 0644')
        if not probe:return self.image_map()
        expected=sha_file(bootstrap)
        measured=docker('run','--rm','--pull','never','--network','none','--read-only','--user','postgres','--cap-drop','ALL','--security-opt','no-new-privileges','--pids-limit','24','--memory','64m','--memory-swap','64m','--label','io.ylreader.upgrade.preflight='+self.dst,
                        '--mount','type=bind,src='+str(bootstrap)+',dst=/bootstrap,readonly','--entrypoint','/bin/sh',PG,
                        '-ec','test -r /bootstrap && test ! -w /bootstrap && sha256sum /bootstrap',label='fixed PostgreSQL user read-only bootstrap probe').decode().split()
        require(len(measured)==2 and measured[0]==expected,'verified bootstrap bytes not readable by postgres')
        return self.image_map()

    def source(self, expected_status, candidate=False, allow_activated=False):
        sr=sql_snapshot(self.src)
        require(sr['instance']==self.expected,'wrong source instance UUID')
        deps={n:dependency(self.get(self.src,n)) for n in ALWAYS}
        for n in ('worker1','worker2'):self.worker_contract(self.get(self.src,n),n,True)
        i=self.get(self.src,'app')
        require(i['State']['Status']==expected_status,'unexpected original App lifecycle')
        if candidate:
            im=app_image(CANDIDATE['local_tag'],CANDIDATE)
            expected_files=self.files+[self.here/'app.overlay.json']
        else:
            im=self.original_id();expected_files=self.files
        require(i['Image']==im,'observed App image does not match frozen identity')
        l=i['Config']['Labels']
        vals=l.get('com.docker.compose.project.config_files','').split(',')
        require(vals==[str(f) for f in expected_files],'running App Compose chain differs from plan')
        require(l.get('com.docker.compose.project.working_dir')==str(self.files[0].parent),'running App Compose working directory differs')
        m=mounts(i['Mounts'])
        declared={v['target']:v for v in self.s_render['services']['app']['volumes']}
        require(set(m)==set(declared),'deployed App storage/TLS mount set mismatch')
        require(all(m[k]['Type']=='bind' and m[k]['Source']==v['source'] and not m[k]['RW']
                    for k,v in declared.items() if v['type']=='bind'),'deployed TLS bind identity differs')
        require(l.get('com.centurylinklabs.watchtower.enable')=='false','running App Watchtower exclusion missing')
        cap=i['HostConfig']
        require(not cap['Privileged'] and cap['ReadonlyRootfs'],'original App isolation mismatch')
        require(i['Config']['User']=='10001:10001' and
                m['/store']['Type']=='volume' and m['/store']['Name']==self.src+'_storage' and m['/store']['RW']
                and m['/tls']['Type']=='bind' and not m['/tls']['RW']
                and all(m['/run/worker-'+str(n)].get('Name')==self.src+'_ipc'+str(n) and not m['/run/worker-'+str(n)]['RW'] for n in (1,2)),
                'original App volume or IPC identity mismatch')
        if expected_status=='running':
            ports={k:v for k,v in i['NetworkSettings']['Ports'].items() if v}
            require(ports=={f'{k}/tcp':[{'HostIp':a,'HostPort':b}] for k,(a,b) in self.port_rows().items()},
                    'running dual HTTPS endpoints differ')
        topology=None
        if expected_status=='running':
            tls=Path(m['/tls']['Source'])
            declared={x['target']:x for x in self.s_render['services']['app']['volumes']}
            require(declared['/tls']['source']==str(tls) and tls.is_dir(),'original App TLS mount differs')
            require(sha_file(tls/'ca.pem')==sha_file(self.ca),'trusted HTTPS CA and mounted probe CA differ')
            for n in ('fullchain.pem','key.pem','ca.pem'):
                actual=(tls/n).resolve(strict=True)
                require(tls.resolve() in actual.parents and actual.is_file() and (n!='key.pem' or not actual.stat().st_mode&0o037),
                        'TLS material outside trusted bind or key privileges too broad')
            live_env=dict(v.split('=',1) for v in i['Config']['Env'])
            require(all(live_env.get(k)==v for k,v in self.s_render['services']['app']['environment'].items()),'App runtime environment differs')
            require('ALL' in (cap.get('CapDrop') or []) and 'no-new-privileges:true' in (cap.get('SecurityOpt') or [])
                    and cap.get('PidsLimit')==128 and cap.get('Memory')==768*1024**2,'App runtime resource boundary differs')
            docker('exec','--user','10001:10001',i['Id'],'/yreader','--v2-ready-probe',label='trusted App-user HTTPS probe')
            net=i['NetworkSettings']['Networks']
            seen={'private','loopback_edge'}|({'source_egress'} if self.egress else set())
            require(set(net)=={self.src+'_'+k for k in seen},'App runtime network membership differs')
            bindings={}
            for k in seen:
                leg=net[self.src+'_'+k]
                n=inspect('network',self.src+'_'+k)
                require(leg['NetworkID']==n['Id'] and (n.get('Labels') or {}).get('com.docker.compose.project')==self.src,'network ownership differs')
                configured=(self.s_render['services']['app']['networks'][k] or {}).get('gw_priority',0)
                require(leg.get('GwPriority',0)==configured,'runtime gateway priority differs')
                if k=='source_egress':
                    require(n['Driver']=='bridge' and not n['Internal'] and not n['EnableIPv6'] and n['Options']==EGRESS_OPTS and set(n['Containers'])=={i['Id']},'runtime egress not App-only or unsafe')
                bindings[k]={'network_id':n['Id'],'gateway':leg.get('Gateway'),'priority':configured}
            for dep in ('pg','valkey'):
                di=self.get(self.src,dep)
                require(not di['HostConfig']['PortBindings'] and set(di['NetworkSettings']['Networks'])=={self.src+'_private'},'source dependency exposure differs')
            route=Path('/proc')/str(i['State']['Pid'])/'net/route'
            gates=[str(ipaddress.IPv4Address(bytes.fromhex(row.split()[2])[::-1])) for row in route.read_text().splitlines()[1:] if row.split()[1]=='00000000']
            if self.egress:require(gates==[bindings['source_egress']['gateway']],'active default route is not the verified App-only egress')
            topology={'bindings':bindings,'default_gates':gates}
        return {'app':i['Id'],'image':im,'app_started':i['State']['StartedAt'],'app_mounts':m,'deps':deps,'once':self.source_once(),'snapshot':sr,'topology':topology}
    def same_cut(self):
        now=self.source('exited')
        cut=self.state['source']
        require(all(now[k]==cut[k] for k in ('app','app_started','app_mounts','deps','once')),'source restarted or its dependencies changed; frozen cut expired')
        require(now['snapshot']['tables']==cut['snapshot']['tables'] and now['snapshot']['schema']==cut['snapshot']['schema'] and now['snapshot']['active']==0,'source data/queue changed during frozen cut')
        for k,v in cut['topology']['bindings'].items():
            live=inspect('network',self.src+'_'+k)
            require(live['Id']==v['network_id'],'source network changed during frozen cut')
            if k=='source_egress':
                require(live['Driver']=='bridge' and not live['Internal'] and not live['EnableIPv6'] and live['Options']==EGRESS_OPTS,
                        'source egress changed during frozen cut')
        return now
    def plan(self):
        self.host()
        if self.state:
            out({'phase':self.state['phase'],'source_project':self.src,'target_project':self.dst,'expected_source':self.expected})
            return
        existing={typ:collect(self.dst,typ) for typ in ('container','network','volume')}
        require(not any(existing.values()),'target already has resources; preserve them and select a new independent project')
        self.check_target_available()
        s=self.source('running')
        self.dual_ready()
        self.verify_source_session()
        self.check_source_acl()
        require(s['snapshot']['active']==0,'source queue not drained; stop writes and wait for active jobs to finish')
        out({'action':'plan (read only)','source_project':self.src,'target_project':self.dst,'instance':self.expected,
             'source_tables':table_counts(s['snapshot']),'source_jobs':s['snapshot']['jobs'],'source_app_id':s['app'],'source_version':'f6-dual-https','egress':'configured' if self.egress else 'closed','topology':s['topology'],
             'review':'maintenance window and exact --confirm UUID required'})
    def check_target_available(self):
        prefix=self.dst
        for typ,sep in (('volume','_'),('network','_'),('container','-')):
            names=docker(typ,'ls',*(['-a'] if typ=='container' else []),'--format','{{.Names}}' if typ=='container' else '{{.Name}}').decode().splitlines()
            require(not any(n==prefix or n.startswith(prefix+sep) for n in names),'existing target name or unlabeled resource; preserve and choose another')
        for netid in docker('network','ls','-q').decode().split():
            nw=inspect('network',netid)
            for row in nw.get('IPAM',{}).get('Config') or []:
                sub=ipaddress.ip_network(row['Subnet'],strict=False)
                require(sub.version!=4 or not self.net.overlaps(sub),'target subnet already allocated')
        with socket.socket() as sock:
            try:sock.bind(('127.0.0.1',self.port))
            except OSError:raise Refuse('target port already occupied') from None
    def volume(self,name):
        return inspect('volume',name)
    def own_volume(self,name):
        v=self.volume(name)
        require(v.get('Driver')=='local' and v.get('Scope')=='local' and not v.get('Options')
                and v.get('Labels',{}).get('io.ylreader.upgrade.run')==self.state['run'],'backup volume identity changed')
    def create_volume(self,name):
        require(inspect('volume',name,True) is None,'backup volume exists; do not overwrite it')
        docker('volume','create','--label','io.ylreader.upgrade.run='+self.state['run'],name,label='new private archive or library volume')
        self.own_volume(name)
    def helper(self,cmd,vols=(),root=False,backup=False,project=None,env=None,timeout=300):
        opts=['run','--rm','--pull','never','--read-only','--network',project+'_private' if project else 'none',
              '--user','0:0' if root else '10001:10001','--cap-drop','ALL','--security-opt','no-new-privileges',
              '--pids-limit','48','--memory','768m','--memory-swap','768m','--cpus','1','--label','io.ylreader.upgrade.run='+self.state['run']]
        if root:opts+=['--cap-add','CHOWN']
        if backup:opts+=['--tmpfs','/tmp:rw,noexec,nosuid,nodev,size=192m,mode=0700,uid=10001,gid=10001']
        for src,dst,ro in vols:opts+=['--mount','type=volume,src='+src+',dst='+dst+(',readonly' if ro else '')]
        for k in (env or {}):opts+=['--env',k]
        opts+=['--entrypoint','/backup' if backup else '/bin/sh',CANDIDATE['local_tag'] if backup else PG]
        if backup:app_image(CANDIDATE['local_tag'],CANDIDATE)
        return docker(*opts,*cmd,extra=env,timeout=timeout,label='Format 2 product step '+cmd[0] if backup else 'isolated read-only helper')
    def helper_env(self,render):
        a=render['services']['app']['environment'];m=render['services']['migrate']['environment']
        return {'DATABASE_URL':m['DATABASE_URL'],'VALKEY_URL':a['VALKEY_URL'],
                **{k:v for k,v in a.items() if k.startswith('YREADER_HEADER_KEY_')}}
    def audit_archive(self):
        self.own_volume(self.state['archive']);self.own_volume(self.state['library'])
        arc=(self.state['archive'],'/archive',True)
        measured=self.helper(['-ec','sha256sum /archive/app.v2 /archive/inventory; stat -c %s /archive/app.v2'],[arc]).decode().splitlines()
        require(len(measured)==3 and measured[2].isdigit(),'archive readback malformed')
        res=report(as_json(self.helper(['v2-inspect','--scratch','/tmp','--max-stage-bytes','134217728','--file','/archive/app.v2','--key-file','/archive/key'],[arc],backup=True)),'inspect')
        require([res['archive_sha256'],res['library_inventory_sha256'],str(res['archive_bytes'])]==[measured[0].split()[0],measured[1].split()[0],measured[2]],'archive size, inventory or SHA256 differs')
        require(res['source_instance']==self.expected and res['library_snapshot']==self.state['library_id']
                and res['tables']==table_counts(self.state['source']['snapshot']),'authenticated archive does not match source facts')
        if 'archive_report' in self.state:require(res==self.state['archive_report'],'previous authenticated archive changed')
        return res
    def backup(self,conf):
        self.confirm(conf);self.phase('new');self.host()
        self.plan()
        s=self.source('running')
        self.host(probe=True)
        self.storage_space(s['app_mounts']['/store']['Name'])
        self.ensure_candidate()
        acl=self.check_source_acl()
        run_id=uuid.uuid4().hex
        self.stage('backup_intent',run=run_id,source=s,original_acl=acl,archive=self.dst+'-archive-'+run_id[:8],
                   library=self.dst+'-library-'+run_id[:8],library_id=str(uuid.uuid4()))
        try:
            run(self.s_cmd+['stop','app'],'stop source App only')
            cut=self.source('exited')
            require(cut['app']==s['app'] and cut['app_started']==s['app_started'] and cut['deps']==s['deps'] and cut['once']==s['once'] and cut['snapshot']['active']==0,'source freeze failed')
            cut['topology']=s['topology']
            self.stage('source_frozen',source=cut)
            arc=self.state['archive'];lib=self.state['library'];store=cut['app_mounts']['/store']['Name']
            self.create_volume(arc);self.create_volume(lib)
            self.helper(['-ec','umask 077; chmod 0700 /archive /library; dd if=/dev/urandom of=/archive/key bs=32 count=1 status=none; chown 10001:10001 /archive/key /archive /library'],[(arc,'/archive',False),(lib,'/library',False)],root=True)
            self.copy_library(store,lib)
            self.helper(['v2-library-seal','--storage','/library','--library-id',self.state['library_id'],'--library-manifest','/archive/inventory'],
                        [(arc,'/archive',False),(lib,'/library',True)],backup=True)
            inv=self.helper(['-ec','sha256sum /archive/inventory'],[(arc,'/archive',True)]).decode().split()[0]
            created=report(as_json(self.helper(['v2-create','--storage','/store','--file','/archive/app.v2','--key-file','/archive/key',
                '--instance',self.expected,'--library-id',self.state['library_id'],'--library-manifest','/archive/inventory',
                '--library-sha256',inv,'--max-stage-bytes','134217728'],[(store,'/store',True),(arc,'/archive',False)],
                backup=True,project=self.src,env=self.helper_env(self.s_render))),'backup')
            aud=self.audit_archive()
            require(created==aud,'backup and authenticated inspect disagree')
            self.same_cut()
            self.stage('backup_verified',archive_report=aud)
            self.log('authenticated_archive',tables=aud['tables'],library_objects=aud['library_objects_required'],
                     library_bytes_not_archived=aud['library_bytes_not_archived'],archive_bytes=aud['archive_bytes'],
                     archive_sha256=aud['archive_sha256'],inventory_sha256=aud['library_inventory_sha256'])
        except (Refuse,KeyboardInterrupt):
            self.log('backup_interrupted_source_recovery_required')
            # Intent remains durable; recover-source starts only the exact old App
            # and invalidates this cut. Never delete evidence automatically.
            raise
    def copy_library(self,source,dest):
        self.helper(['-ec','test ! -e /copy/local; if test -d /original/local; then cp -r /original/local /copy/local; else mkdir /copy/local; fi'],
                    [(source,'/original',True),(dest,'/copy',False)])
    def recover_source(self,conf):
        self.confirm(conf);self.phase('backup_intent','source_frozen','backup_verified','target_creating','target_prepared','restore_writing','restore_written_verified','restored')
        s=self.state['source']
        old=self.get(self.src,'app')
        require(old['Id']==s['app'] and old['Image']==s['image']==self.original_id() and old['State']['Status'] in ('exited','running'),'cannot safely resume original App')
        require({n:dependency(self.get(self.src,n)) for n in ALWAYS}==s['deps'] and sql_snapshot(self.src)['instance']==self.expected,'original dependencies or instance changed')
        if old['State']['Status']=='exited':docker('start',s['app'],label='restart original stopped App')
        self.stage('source_recovered_cut_expired')
        end=time.monotonic()+35
        while True:
            try:
                self.dual_ready()
                self.log('recovered_original_https_ready')
                break
            except Refuse:
                if time.monotonic()>=end:raise
                time.sleep(1)

    def target_meta(self):
        env=self.here/'target.env'
        require(file(env,True) and sha_file(env)==self.state.get('target_env_sha256'),'private target env changed')
        cmd=compose(self.dst,env,[ROOT/'target.compose.yaml'])
        r=as_json(run(cmd+['config','--format','json'],'restore target render'))
        require(digest(r)==self.state['target_render'],'target Compose changed')
        return cmd,r
    def target_input(self):
        tls=self.here/'target-tls';tls.mkdir(mode=0o750)
        origin='https://127.0.0.1:'+str(self.port)
        run(['/usr/bin/openssl','req','-new','-x509','-newkey','rsa:2048','-nodes','-days','2','-subj','/CN=YLReader isolated restore',
             '-addext','subjectAltName=IP:127.0.0.1','-addext','extendedKeyUsage=serverAuth',
             '-keyout',str(tls/'key.pem'),'-out',str(tls/'fullchain.pem')],'generate temporary loopback restore certificate')
        shutil.copyfile(tls/'fullchain.pem',tls/'ca.pem')
        os.chown(tls,0,10001);os.chmod(tls,0o750)
        for n in ('fullchain.pem','key.pem','ca.pem'):os.chown(tls/n,0,10001);os.chmod(tls/n,0o640)
        app=self.s_render['services']['app']['environment']
        settings={
            'YLREADER_V2_ORIGIN':origin,'YLREADER_V2_HTTPS_PORT':str(self.port),'YLREADER_V2_TLS_DIR':str(tls),
            'YLREADER_V2_SUBNET':str(self.net),'YLREADER_V2_PG_IP':str(self.net.network_address+11),
            'YLREADER_V2_VALKEY_IP':str(self.net.network_address+12),'YLREADER_SEED_USER':'neverrestoreseed',
            'YLREADER_HEADER_KEY':app['YREADER_HEADER_KEY_primary']
        }
        require(set(k for k in app if k.startswith('YREADER_HEADER_KEY_'))=={'YREADER_HEADER_KEY_primary'},
                'multiple source header keys require an independently approved restore plan')
        for k in ('PG_BOOTSTRAP','MIGRATOR','APP','VALKEY','SEED'): settings['YLREADER_'+k+'_PASSWORD']=secrets.token_urlsafe(32)
        require(all(isinstance(v,str) and re.fullmatch(r'[A-Za-z0-9_./:@+=-]+',v) for v in settings.values()),'unsupported target env value')
        env=self.here/'target.env'
        atomic(env,''.join(k+'='+v+'\n' for k,v in settings.items()).encode())
        cmd=compose(self.dst,env,[ROOT/'target.compose.yaml'])
        r=as_json(run(cmd+['config','--format','json'],'restore target render'))
        # Use the immutable published base to derive target settings, never the source's LAN/egress.
        require(set(r['services'])==set(ROLE) and
                r['services']['app']['ports'][0]['host_ip']=='127.0.0.1' and
                r['networks']['private']['internal'] is True,'invalid target service topology')
        self.stage('target_creating',target_env_sha256=sha_file(env),target_render=digest(r),
                   target_origin=origin,target_ca_sha=sha_file(tls/'ca.pem'))
        return cmd,r
    def start_short(self,name):
        i=self.get(self.dst,name)
        require(i['State']['Status']=='created','refuse repeated one-shot initialization')
        docker('start',i['Id'],label='start '+name)
        code=docker('wait',i['Id'],timeout=90,label='wait once for '+name).decode().strip()
        require(code=='0' and one_shot(self.get(self.dst,name)),name+' did not exit 0')
    def start_long(self,name):
        i=self.get(self.dst,name)
        if i['State']['Status']=='created':docker('start',i['Id'],label='start '+name)
        else:require(i['State']['Status']=='running','will not restart failed dependency '+name)
        until=time.monotonic()+45
        while time.monotonic()<until:
            cur=self.get(self.dst,name)
            if ongoing(cur,name.startswith('worker')):
                if name.startswith('worker'):self.worker_contract(cur,name,True)
                return
            state=cur['State']
            require(state['Status']=='running' and (state.get('Health') or {}).get('Status')!='unhealthy',name+' exited or unhealthy')
            time.sleep(0.4)
        raise Refuse(name+' readiness timeout')
    def validate_target_mounts(self,render,active_names):
        # All mounts are derived from exact target Compose. No cross-project
        # resources are accepted. Observe one narrow PG implicit-volume exception.
        explicit=set()
        source_used={m['Name'] for dep in self.state['source']['deps'].values() for m in dep['mounts'].values() if 'Name' in m}
        source_used.add(self.state['source']['app_mounts']['/store']['Name'])
        target_images=self.image_map()
        peers={}
        for name in active_names:
            v=self.get(self.dst,name)
            require(v['Image']==target_images[ROLE[name]]['Id'],'target service image mismatch')
            require(not v['HostConfig'].get('Privileged') and v['HostConfig'].get('NetworkMode')!='host','target service isolation mismatch')
            declared=render['services'][name].get('volumes') or []
            m=mounts(v.get('Mounts'))
            expected={x['target']:x for x in declared}
            require(len(expected)==len(declared) and set(expected)<=set(m),'target missing an explicit mount')
            for dst,x in expected.items():
                j=m[dst]
                require(j['Type']==x['type'] and j['RW'] is (not bool(x.get('read_only'))),'target mount type/permissions mismatch')
                if j['Type']=='volume':
                    vol=render['volumes'][x['source']]['name']
                    meta=self.volume(vol)
                    require(j.get('Name')==vol and vol.startswith(self.dst+'_') and vol not in source_used and meta.get('Options') in (None,{})
                            and meta.get('Driver')=='local' and (meta.get('Labels') or {}).get('com.docker.compose.project')==self.dst,
                            'target named volume ownership mismatch')
                    explicit.add(vol)
                else:
                    require(j['Type']=='bind' and j['Source']==x['source'] and not j['RW'],'target bind mismatch')
            for extra in set(m)-set(expected):
                require(name=='permissions' and len(set(m)-set(expected))==1,'unexpected extra mount')
                j=m[extra]
                require(j.get('Type')=='volume' and 'Name' in j,'unexpected implicit mount type')
                holders=docker('ps','-aq','--filter','volume='+j['Name']).decode().split()
                require(implicit_permission_mount(j,target_images['pg']['Config']['Volumes'],self.volume(j['Name']),holders,extra,source_used|explicit)
                        and v['Id'].startswith(holders[0]),'unverified PG implicit anonymous volume')
                peers[name]=j['Name']
        return peers
    def live_origin(self):
        ca=self.here/'target-tls/ca.pem'
        require(sha_file(ca)==self.state['target_ca_sha'],'restore TLS trust material changed')
        self.ready(self.state['target_origin'],ca)
    def prepare(self,conf):
        self.confirm(conf);self.phase('backup_verified')
        self.host();self.same_cut();self.audit_archive();self.check_target_available()
        require(not any(collect(self.dst,k) for k in ('container','network','volume')),'restore target already exists; preserve it and select a new target')
        cmd,r=self.target_input()
        run(cmd+['create','--no-build','--pull','never',*ALWAYS,*SINGLE],'create isolated target without App')
        require({self.get(self.dst,n)['Id'] for n in (*ALWAYS,*SINGLE)}==set(collect(self.dst,'container')),'unexpected service on new restore project')
        extra=self.validate_target_mounts(r,(*ALWAYS,*SINGLE))
        self.start_short('permissions');self.start_long('pg');self.start_short('migrate')
        self.start_long('valkey')
        for n in ('worker1','worker2'):self.start_long(n)
        x=sql_snapshot(self.dst)
        require(x['instance']!=self.expected and x['schema']==self.state['source']['snapshot']['schema']
                and not any(table_counts(x).values()) and x['sessions']==x['jobs']==0,'restore requires new empty ready database')
        vr=self.valkey_id()
        self.stage('target_prepared',target_instance=x['instance'],target_valkey=vr,target_anonymous=extra,
                   target_deps={n:dependency(self.get(self.dst,n)) for n in ALWAYS},
                   target_once={n:{k:self.get(self.dst,n)[k] for k in ('Id','Image')} for n in SINGLE})
        self.log('target_checkpoint',target_instance=x['instance'],states=filter_output_status(self.dst,(*ALWAYS,*SINGLE)),anonymous_permissions_volume=extra.get('permissions'))
    def valkey_id(self):
        cmd=['exec',self.dst+'-valkey-1','sh','-ec','REDISCLI_AUTH="$VALKEY_PASSWORD" valkey-cli --raw "$@"','--']
        r=docker(*cmd,'info','server',label='read isolated Valkey identity').decode()
        match=re.search(r'^run_id:([a-f0-9]{40})\r?$',r,re.M)
        require(match and docker(*cmd,'dbsize').strip()==b'0','target Valkey must be empty and identified')
        return match.group(1)
    def restore(self,conf):
        self.confirm(conf)
        if self.state.get('phase')=='backup_verified':self.prepare(conf)
        if self.state.get('phase')=='restore_written_verified':return self.verify_restored()
        self.phase('target_prepared')
        self.same_cut();prior=self.audit_archive()
        cmd,r=self.target_meta()
        extra=self.validate_target_mounts(r,(*ALWAYS,*SINGLE))
        expected=self.state['target_once']
        require(extra==self.state['target_anonymous'] and {self.get(self.dst,n)['Id'] for n in (*ALWAYS,*SINGLE)}==set(collect(self.dst,'container')),'target objects unexpectedly changed')
        for n in SINGLE:
            i=self.get(self.dst,n)
            require(one_shot(i) and {k:i[k] for k in ('Id','Image')}==expected[n],'target one-shot identity changed')
        for n in ALWAYS:
            i=self.get(self.dst,n)
            require(dependency(i)==self.state['target_deps'][n] and ongoing(i,n.startswith('worker')),'target dependencies changed or not live')
        t=sql_snapshot(self.dst)
        require(t['instance']==self.state['target_instance'] and t['schema']==self.state['source']['snapshot']['schema'] and
                not any(table_counts(t).values()) and t['sessions']==t['jobs']==0,'target no longer empty/identical')
        require(self.valkey_id()==self.state['target_valkey'],'target Valkey generation changed')
        store=self.dst+'_storage'
        self.copy_library(self.state['library'],store)
        self.stage('restore_writing')
        response=as_json(self.helper(['v2-restore','--scratch','/tmp','--storage','/store','--file','/archive/app.v2','--key-file','/archive/key',
              '--instance',t['instance'],'--library-id',self.state['library_id'],'--valkey-run-id',self.state['target_valkey'],
              '--max-stage-bytes','134217728'],[(store,'/store',False),(self.state['archive'],'/archive',True)],
              backup=True,project=self.dst,env=self.helper_env(r),timeout=480))
        require(report(response,'restore')==prior and response['target_instance']==t['instance'],'restore report did not confirm matching authenticated inputs')
        s=sql_snapshot(self.dst)
        require(s['instance']==t['instance'] and s['sessions']==s['jobs']==0 and s['tables']==self.state['source']['snapshot']['tables'] and s['schema']==self.state['source']['snapshot']['schema'],
                'target logical contents or non-replay guarantee differs')
        self.stage('restore_written_verified')
        return self.verify_restored()

    def verify_restored(self):
        self.phase('restore_written_verified')
        self.same_cut()
        prior=self.audit_archive()
        cmd,r=self.target_meta()
        s=sql_snapshot(self.dst)
        require(s['instance']==self.state['target_instance'] and s['jobs']==0 and business(s)==business(self.state['source']['snapshot']), 'written target differs from verified archive')
        require({n:dependency(self.get(self.dst,n)) for n in ALWAYS}==self.state['target_deps'],'target dependencies changed before HTTPS verification')
        run(cmd+['up','-d','--no-deps','--wait','--wait-timeout','45','--no-build','--pull','never','app'],'start restored App only',timeout=60)
        self.validate_target_mounts(r,(*ALWAYS,*SINGLE,'app'))
        self.live_origin()
        account=self.live_business(self.state['target_origin'],self.here/'target-tls/ca.pem',verify_old=True)
        after=sql_snapshot(self.dst)
        require(after['instance']==s['instance'] and after['jobs']==0 and business(after)==business(s),'HTTPS witness modified restored business data')
        self.stage('restored',verified_account=account,target_post_witness=business(after))
        self.log('verified_distinct_restore',restored_instance=s['instance'],excluded=prior['excluded'],
                 tables=prior['tables'],library_objects=prior['library_objects_required'])

    def client(self,ca,origin=None,jar=None):
        class Direct(urllib.request.HTTPRedirectHandler):
            def redirect_request(self,*args,**kw):return None
        ctx=ssl.create_default_context(cafile=str(ca))
        handler=urllib.request.HTTPSHandler(context=ctx)
        if origin==self.public:
            # Route only this pinned IPv4 origin to its verified private Docker
            # binding; retain the actual URL authority, Host and TLS verification.
            expected=urllib.parse.urlsplit(self.public)
            bind=self.public_bind
            class BoundHTTPS(urllib.request.HTTPSHandler):
                def https_open(self,req):
                    require(req.host==expected.netloc,'unexpected public probe authority')
                    def conn(host,**kw):
                        c=http.client.HTTPSConnection(host,**kw)
                        c._create_connection=lambda address,timeout,source: socket.create_connection(
                            (bind,expected.port),timeout,source)
                        return c
                    return self.do_open(conn,req,context=ctx)
            handler=BoundHTTPS()
        return urllib.request.build_opener(urllib.request.ProxyHandler({}),handler,
                                            Direct(),urllib.request.HTTPCookieProcessor(jar))
    def storage_space(self,volume):
        measured=docker('run','--rm','--pull','never','--user','10001:10001','--network','none','--read-only','--cap-drop','ALL',
          '--security-opt','no-new-privileges','--pids-limit','24','--memory','64m','--memory-swap','64m','--label','io.ylreader.upgrade.preflight='+self.dst,
          '--mount','type=volume,src='+volume+',dst=/store,readonly','--entrypoint','/bin/sh',PG,'-ec','du -sb /store',label='size source object volume').decode().split()
        require(len(measured)==2 and measured[0].isdigit(),'unverified object storage size')
        root=Path(as_json(docker('info','--format','{{json .}}'))['DockerRootDir'])
        n=int(measured[0])
        require(shutil.disk_usage(root).free>=2*n+5*1024**3,'insufficient backup+restore object space')
        self.log('storage_preflight',source_storage_bytes=n,required_free_bytes=2*n+5*1024**3)
    def verify_source_session(self):
        v=as_json(self.verify_path.read_bytes())
        require(re.fullmatch(r'__Host-ylreader_sid=[A-Za-z0-9_-]{30,128}',v['old_cookie']) is not None and true_uuid(v['user_id']),'invalid old session witness')
        req=urllib.request.Request(self.origin+'/api/v1/auth/me',headers={'Cookie':v['old_cookie']})
        try:
            with self.client(self.ca).open(req,timeout=8) as r:
                require(r.status==200 and as_json(r.read(8192)).get('id')==v['user_id'],'source account witness mismatch')
        except (OSError,urllib.error.URLError):raise Refuse('source session witness is not currently valid') from None
        require(type(v.get('version')) is int and v['version']==2,'private witness version 2 required')
        matched_witness(v['books'],read_book_witness(self.src,v['user_id'],v['books']))
        self.log('actual_source_session_authenticated_before_freeze',status=200)
    def ready(self,url,ca,candidate=False):
        try:
            with self.client(ca,url).open(url+'/readyz',timeout=8) as r:
                j=as_json(r.read(8192))
            current_source = url in (self.origin,self.public)
            expected={} if candidate or current_source else {k:'ok' for k in ('postgres','redis','schema','sandbox')}
            require(j=={'status':'ok','checks':expected},'version-bound TLS readiness contract failed')
        except (OSError,urllib.error.URLError):raise Refuse('trusted HTTPS readyz unavailable') from None
    def dual_ready(self):
        for origin,ca in ((self.origin,self.ca),(self.public,self.public_ca)):
            self.ready(origin,ca)
            try:
                with self.client(ca,origin).open(origin+'/login',timeout=8) as r:
                    require(r.status==200 and r.headers.get('Content-Type','').startswith('text/html')
                            and len(r.read(262144))>0,'HTTPS login assets unavailable')
            except (OSError,urllib.error.URLError):raise Refuse('verified HTTPS /login unavailable') from None
        self.log('dual_https_ready_and_login_html',status=200)
    def live_business(self,origin,ca,verify_old=False):
        v=as_json(self.verify_path.read_bytes())
        require(isinstance(v,dict) and set(v)=={'version','username','password','user_id','old_cookie','sources','books'} and type(v['version']) is int and v['version']==2
                and true_uuid(v['user_id']) and isinstance(v['username'],str) and isinstance(v['password'],str)
                and 0<len(v['password'].encode('utf-8'))<=256 and isinstance(v['sources'],list) and isinstance(v['books'],list)
                and len(v['books'])<=16 and len(v['sources'])<=500,'invalid protected business witness')
        require(all(true_uuid(x) for x in v['sources']) and
                re.fullmatch(r'__Host-ylreader_sid=[A-Za-z0-9_-]{30,128}',v['old_cookie']) is not None,
                'need a previously established session witness; no token printed')
        headers={};client=self.client(ca,origin)
        def request(label,path,method='GET',body=None,wanted=200,cookie=None):
            h=dict(headers)
            if method!='GET':h.update({'Origin':origin,'X-YLReader-CSRF':'1','Content-Type':'application/json'})
            if cookie:h['Cookie']=cookie
            try:
                req=urllib.request.Request(origin+'/api/v1'+path,None if body is None else stable(body).encode(),h,method=method)
                try:
                    with client.open(req,timeout=10) as r: status,hh,raw=r.status,r.headers,r.read(2*1024**2+1)
                except urllib.error.HTTPError as r: status,hh,raw=r.code,r.headers,r.read(8192)
            except (OSError,urllib.error.URLError):raise Refuse('HTTPS business check unavailable: '+label) from None
            if label=='HTTPS login' and status==429:
                value=hh.get('Retry-After','')
                if value.isdecimal() and 1<=int(value)<=12:raise LoginRetry(int(value))
            require(status==wanted and len(raw)<=2*1024**2,'HTTPS business check failed: '+label+' status '+str(status))
            if hh.get('Content-Type','').startswith('application/json'):return as_json(raw),hh
            return raw,hh
        if verify_old:
            request('source session not replayed','/auth/me',wanted=401,cookie=v['old_cookie'])
            self.log('old_source_cookie_denied_on_independent_restore',status=401)
        try:
            me,h=request('HTTPS login','/auth/login','POST',{'username':v['username'],'password':v['password'],'remember':False})
        except LoginRetry as delay:
            self.log('login_budget_retry_once',seconds=delay.seconds)
            time.sleep(delay.seconds)
            me,h=request('HTTPS login','/auth/login','POST',{'username':v['username'],'password':v['password'],'remember':False})
        sid=h.get('X-YLReader-Session','')
        require(me.get('id')==v['user_id'] and true_uuid(sid) and any(x.startswith('__Host-ylreader_sid=') and 'Secure' in x for x in h.get_all('Set-Cookie',[])),
                'authenticated HTTPS account differs')
        headers.update({'X-YLReader-Account':v['user_id'],'X-YLReader-Session':sid})
        me,_=request('current account','/auth/me')
        require(me.get('id')==v['user_id'],'authenticated principal identity mismatch')
        raw,_=request('book collection','/books')
        require(isinstance(raw.get('items'),list),'bad books projection')
        raw,_=request('source collection','/sources')
        # Complete source ID verification via the export-independent ID-keyed route;
        # list projections are paginated, so they cannot serve as membership proof.
        for x in v['sources']:
            source,_=request('selected source identity','/sources/'+x)
            require(source.get('id')==x,'source ID differs')
        project=self.dst if verify_old else self.src
        proof=read_book_witness(project,v['user_id'],v['books'])
        rows=matched_witness(v['books'],proof)
        for b in v['books']:
            row=rows[b['id']]
            local=b['kind']=='local'
            generic={'id','kind','progress_index','bookmark_note'}
            allowed=(generic | {'chapter_index','marker','cover_sha256'}) if local else generic
            require(set(b)<=allowed,'unexpected book witness fields')
            if local:
                require(type(b.get('chapter_index')) is int and b['chapter_index']>=0
                        and isinstance(b.get('marker'),str) and b['marker'],'local book requires chapter marker')
            path='/books/'+b['id']
            body,_=request('owned book metadata',path)
            require(body.get('id')==b['id'] and body.get('book_type')==row['kind']
                    and body.get('name')==row['name'] and body.get('author')==row['author']
                    and body.get('active_source_id')==row['active_source_id']
                    and body.get('total_chapters')==row['total_chapters'],'owned book projection differs from storage')
            if local:
                body,_=request('selected local chapter read',path+'/content?chapter_index='+str(b['chapter_index']))
                require(b['marker'] in json.dumps(body,ensure_ascii=False),'selected chapter witness did not match')
            if 'cover_sha256' in b:
                raw,_=request('cover identity',path+'/cover')
                require(isinstance(raw,bytes) and hashlib.sha256(raw).hexdigest()==b['cover_sha256'],'cover content differs')
            if 'progress_index' in b:
                raw,_=request('reading progress',path+'/progress')
                require(type(b['progress_index']) is int and raw.get('chapter_index')==b['progress_index'],'progress differs')
            if 'bookmark_note' in b:
                raw,_=request('bookmark continuity',path+'/bookmarks')
                require(isinstance(b['bookmark_note'],str) and b['bookmark_note']
                        and b['bookmark_note'] in json.dumps(raw,ensure_ascii=False),'bookmark differs')
        self.log('owned_read_only_book_witness', local=proof['counts']['local'],online=proof['counts']['online'],
                 sampled=len(rows),sampled_catalog_rows=sum(x['catalog_count'] for x in rows.values()),
                 sampled_mappings=sum(x['mapping_count'] for x in rows.values()))
        self.log('trusted_https_business',mode='restore' if verify_old else 'source',books=len(v['books']),sources=len(v['sources']))
        return v['user_id']
    def candidate_command(self):
        overlay=self.here/'app.overlay.json'
        expected=stable({'services':{'app':{'image':CANDIDATE['local_tag']}}})+'\n'
        if overlay.exists():require(file(overlay,True).read_text()==expected,'private App overlay changed')
        else:atomic(overlay,expected.encode())
        cmd=self.s_cmd+['-f',str(overlay)]
        new=as_json(run(cmd+['config','--format','json'],'candidate source Compose render'))
        image=new['services']['app']['image']
        require(image==CANDIDATE['local_tag'],'candidate selection mismatch')
        new['services']['app']['image']=self.original_ref
        require(digest(new)==self.source_shape,'change other than App image detected')
        return cmd
    def start_app(self,cmd):
        run(cmd+['up','-d','--no-deps','--force-recreate','--wait','--wait-timeout','30','--no-build','--pull','never','app'],
            'replace App only',timeout=45)
    def ensure_candidate(self):
        keyproof(self.tar)
        tag=CANDIDATE['local_tag']
        if app_image(tag,CANDIDATE,True) is None:
            docker('image','load','-i',str(self.tar),timeout=90,label='load approved F6 local archive')
        return app_image(tag,CANDIDATE)
    def reconcile(self):
        cut=self.state['source']
        sr=sql_snapshot(self.src)
        require(sr['instance']==self.expected and sr['schema']==cut['snapshot']['schema'] and sr['active']==0,
                'original schema, database identity or queue changed')
        require({n:dependency(self.get(self.src,n)) for n in ALWAYS}==cut['deps'] and self.source_once()==cut['once'],
                'original dependencies or persistent one-shot identities changed')
        observed=self.get(self.src,'app')
        f6=app_image(CANDIDATE['local_tag'],CANDIDATE)
        allowed={cut['image']:self.files,f6:self.files+[self.here/'app.overlay.json']}
        require(observed['Image'] in allowed and mounts(observed['Mounts'])==cut['app_mounts'] and
                observed['Config']['Labels'].get('com.docker.compose.project.config_files','').split(',')
                ==[str(f) for f in allowed[observed['Image']]],'unknown App image, Compose chain or mounts')
        for k,v in cut['topology']['bindings'].items():
            require(inspect('network',self.src+'_'+k)['Id']==v['network_id'],'original network identity changed')
        self.check_source_acl()
        return sr,observed,f6
    def upgrade(self,conf,checkpoint=None):
        self.confirm(conf);self.phase('restored','stop_intent','acl_pending','acl_enabled','starting_f6r2')
        self.host();self.audit_archive();self.live_origin()
        current=sql_snapshot(self.dst)
        require({n:dependency(self.get(self.dst,n)) for n in ALWAYS}==self.state['target_deps'],'restored target dependencies changed')
        require(current['instance']==self.state['target_instance'] and current['jobs']==0 and business(current)==self.state['target_post_witness'],'independent restored target changed')
        self.ensure_candidate()
        cmd=self.candidate_command()
        if self.state['phase']=='restored':
            self.same_cut(); self.check_source_acl(); self.stage('stop_intent')
        sr,app,candidate=self.reconcile()
        require(business(sr)==business(self.state['source']['snapshot']),'source business data changed during frozen cut')
        if app['Image']!=candidate:
            require(app['State']['Status'] in ('running','exited'),'old App lifecycle unknown')
            if app['State']['Status']=='running':
                require(self.state['phase']=='stop_intent','unexpected running old App')
                run(self.s_cmd+['stop','app'],'stop original App only')
            if self.state['phase'] in ('stop_intent','acl_pending'):
                self.stage('acl_pending')
                if checkpoint=='stopped':
                    self.check_source_acl()
                    return
            self.check_source_acl();self.stage('acl_enabled')
            if checkpoint=='authorized':return
        else:
            require(self.state['phase']=='starting_f6r2' and not checkpoint,'unexpected F6 prior to start phase')
        self.stage('starting_f6r2')
        try:
            if app['Image']!=candidate or app['State']['Status']!='running':self.start_app(cmd)
            s=self.source('running',candidate=True)
            cut=self.state['source']
            require(all(s[k]==cut[k] for k in ('deps','once','app_mounts','topology')) and business(s['snapshot'])==business(cut['snapshot']),
                    'upgrade changed dependencies, mounts, topology or logical data')
            self.check_source_acl()
            self.dual_ready()
            require(all(self.live_business(origin,ca)==self.state['verified_account']
                    for origin,ca in ((self.origin,self.ca),(self.public,self.public_ca))),'source account differs after upgrade')
            require(business(sql_snapshot(self.src))==business(s['snapshot']),'HTTPS witness altered source data')
            self.stage('upgraded',candidate_app=s['app'])
        except Refuse:
            self.log('f6r2_start_or_health_failed_attempting_app_only_rollback')
            self.rollback(conf,automatic=True)
            raise Refuse('F6 R2 failed; frozen F6 App and unchanged original ACL were checked')
    def rollback(self,conf,automatic=False):
        self.confirm(conf);self.phase('stop_intent','acl_pending','acl_enabled','starting_f6r2','upgraded','rolling_back')
        self.host()
        cut=self.state['source']
        sr,app,candidate=self.reconcile()
        if automatic:require(business(sr)==business(cut['snapshot']),'automatic rollback refused: writes observed')
        self.stage('rolling_back')
        if app['State']['Status']=='running' and app['Image']==candidate:
            docker('stop',app['Id'],label='stop exact R2 App only')
        self.check_source_acl()
        self.start_app(self.s_cmd)
        s=self.source('running')
        require(all(s[k]==cut[k] for k in ('deps','once','app_mounts','topology')) and business(s['snapshot'])==business(sr),
                'F6 rollback changed source data or dependencies')
        self.dual_ready()
        require(all(self.live_business(origin,ca)==self.state['verified_account']
                    for origin,ca in ((self.origin,self.ca),(self.public,self.public_ca))),'F6 rollback account witness differs')
        self.stage('rolled_back',rollback_app=s['app'])
        self.log('f6_identity_and_original_acl_verified',automatic=automatic,source_instance=self.expected)
    def status(self):
        out({'phase':self.state.get('phase','new'),'source':self.src,'target':self.dst,'expected_instance':self.expected})
        for project in (self.src,self.dst):
            raw=docker('ps','-a','--filter','label=com.docker.compose.project='+project,'--format','{{.Names}} {{.Status}}').decode().splitlines()
            out({'project':project,'container_states':raw})

def main():
    os.umask(0o077)
    p=argparse.ArgumentParser(description='YLReader V2 local upgrade; credentials and Docker stderr are never printed.')
    p.add_argument('--config',required=True)
    p.add_argument('command',choices=('plan','status','backup','prepare-restore','restore','upgrade','rollback','recover-source'))
    p.add_argument('--checkpoint',choices=('stopped','authorized'),help='planned pause during upgrade only; re-run upgrade or rollback to resume')
    p.add_argument('--confirm-downtime',action='store_true',help='operator confirms maintenance window and service interruption')
    p.add_argument('--confirm',help='explicit instance UUID required for all writes')
    a=p.parse_args()
    try:
        require(a.checkpoint is None or a.command=='upgrade','checkpoint requires upgrade')
        from extract_install import MEMBERS
        manifest={}
        for line in file(ROOT/'SHA256SUMS',True).read_text().splitlines():
            h,sep,k=line.partition('  ')
            require(sep and k in MEMBERS-{'SHA256SUMS'} and k not in manifest
                    and re.fullmatch(r'[a-f0-9]{64}',h),'invalid private install member manifest')
            manifest[k]=h
        require(set(manifest)==MEMBERS-{'SHA256SUMS'} and all(
            sha_file(file(ROOT/k,k!='bootstrap-postgres.sh'))==h for k,h in manifest.items()),
            'installed package member differs from sealed manifest')
        u=Upgrade(a.config)
        if a.command in ('plan','status'):
            getattr(u,a.command)();return 0
        require(a.confirm_downtime,'explicit maintenance-window / downtime confirmation required')
        require(os.geteuid()==0,'run as trusted Docker host administrator')
        lock=Path('/run/lock')/('ylreader-upgrade-'+u.src+'.lock')
        fd=os.open(lock,os.O_CREAT|os.O_RDWR|os.O_NOFOLLOW,0o600)
        st=os.fstat(fd)
        require(stat.S_ISREG(st.st_mode) and st.st_uid==0 and stat.S_IMODE(st.st_mode)==0o600 and st.st_nlink==1,'unsafe project lock file')
        with os.fdopen(fd,'w') as f:
            try:fcntl.flock(f,fcntl.LOCK_EX|fcntl.LOCK_NB)
            except BlockingIOError:raise Refuse('project is locked by another upgrade') from None
            # Re-read under lock to see any previous interrupted operations.
            u=Upgrade(a.config)
            if a.command=='upgrade':u.upgrade(a.confirm,a.checkpoint);return 0
            {'backup':u.backup,'prepare-restore':u.prepare,'restore':u.restore,'upgrade':u.upgrade,
             'rollback':u.rollback,'recover-source':u.recover_source}[a.command](a.confirm)
        return 0
    except Refuse as e:
        print('REFUSE:',e,file=sys.stderr);return 3
    except KeyboardInterrupt:
        print('STOP: interrupted; inspect durable status before any further write',file=sys.stderr);return 75
    except (ValueError,KeyError,TypeError,AttributeError,OSError):
        print('REFUSE: local input or operation not confirmed; inspect durable status',file=sys.stderr);return 3

if __name__=='__main__':
    sys.exit(main())
