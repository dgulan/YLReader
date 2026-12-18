#!/usr/bin/env python3
import argparse,base64,hashlib,ipaddress,json,os,pathlib,re,shutil,stat,subprocess,urllib.parse,zipfile
MANIFEST_TYPES = {
    'application/vnd.oci.image.manifest.v1+json',
    'application/vnd.docker.distribution.manifest.v2+json',
}
DIGEST = re.compile(r'sha256:[0-9a-f]{64}')

def numeric_version(raw):
    check(isinstance(raw, str) and re.fullmatch(r'[0-9]+\.[0-9]+', raw), 'UNKNOWN Docker API')
    return tuple(map(int, raw.split('.')))

def verify_loaded(x, image, role, legacy):
    ref = image['ref']
    manifest = image['platform_manifest']
    check(ref.endswith('@'+manifest) and DIGEST.fullmatch(manifest) and
          DIGEST.fullmatch(image['config_digest']) and image['diff_ids'] and
          all(DIGEST.fullmatch(d) for d in image['diff_ids']), 'invalid single-platform binding: '+role)
    check(x.get('Os') == 'linux' and x.get('Architecture') == 'amd64' and
          x.get('Variant') in (None, '') and x.get('RootFS',{}).get('Type') == 'layers' and
          x.get('RootFS',{}).get('Layers') == image['diff_ids'], 'loaded image content/platform mismatch: '+role)
    names = {ref}
    if role == 'pg':
        names |= {ref[len('docker.io/library/'):],
                  ref[len('docker.io/'):]}
    if role == 'valkey':
        names.add(ref[len('docker.io/'):])
    refs = x.get('RepoDigests')
    check(isinstance(refs, list) and names.intersection(refs), 'loaded repository digest mismatch: '+role)
    image_id = x.get('Id')
    desc = x.get('Descriptor')
    if desc is not None:
        check(isinstance(desc, dict) and desc.get('mediaType') in MANIFEST_TYPES and
              desc.get('digest') == manifest, 'loaded platform manifest mismatch: '+role)
        platform = desc.get('platform')
        check(platform is None or (platform.get('os') == 'linux' and platform.get('architecture') == 'amd64'
                                    and not platform.get('variant')), 'unexpected descriptor platform: '+role)
    check(image_id == image['config_digest'] or
          (not legacy and desc is not None and image_id == manifest),
          'unrecognized loaded image ID: '+role)

def trusted_owned(path, is_file):
    path = pathlib.Path(path).resolve(strict=True)
    check(path.is_file() if is_file else path.is_socket(), 'wrong Docker CLI/socket type')
    leaf = path.stat()
    check(leaf.st_uid == 0 and not leaf.st_mode & (0o022 if is_file else 0o002)
          and (not is_file or leaf.st_mode & 0o111), 'untrusted Docker CLI/socket')
    for ancestor in path.parents:
        st = ancestor.stat()
        check(st.st_uid == 0 and not st.st_mode & 0o022, 'untrusted Docker CLI/socket parent')
    return path

def docker_local(path):
    check(not any(k in os.environ for k in
          ('DOCKER_HOST','DOCKER_CONTEXT','DOCKER_API_VERSION','DOCKER_CONFIG','DOCKER_TLS_VERIFY',
           'DOCKER_CERT_PATH','COMPOSE_FILE','COMPOSE_PROFILES','COMPOSE_PROJECT_NAME')),
          'unset Docker/Compose environment overrides')
    found = path or shutil.which('docker', path='/usr/bin:/bin:/usr/local/bin:/var/packages/ContainerManager/target/usr/bin')
    check(found and pathlib.Path(found).is_absolute(), 'trusted absolute Docker CLI required')
    exe = trusted_owned(found, True)
    sock = trusted_owned('/var/run/docker.sock', False)
    return [str(exe),'--host','unix://'+str(sock)]

def true_field(info, key):
    check(info.get(key) is True, key+' capability '+('UNSUPPORTED' if info.get(key) is False else 'UNKNOWN'))

def cpu_set(raw):
    check(isinstance(raw, str) and re.fullmatch(r'[0-9]+(?:-[0-9]+)?(?:,[0-9]+(?:-[0-9]+)?)*', raw), 'invalid CPU set')
    out=set()
    for part in raw.split(','):
        limits=list(map(int, part.split('-')))
        first,last=limits[0],limits[-1]
        check(first <= last <= 65535, 'invalid CPU range')
        out.update(range(first,last+1))
    return out

def admission(info, profile, assigned, allowed):
    for key in ('MemoryLimit','SwapLimit','PidsLimit'):
        true_field(info,key)
    check(info.get('OSType')=='linux' and info.get('Architecture') in ('x86_64','amd64'), 'linux/amd64 Engine required')
    check(info.get('CgroupVersion') == '2', 'fixed RC.1 Worker requires a private cgroup v2')
    true_field(info,'CpuCfsPeriod')
    true_field(info,'CpuCfsQuota')
    if profile == 'cpuset':
        true_field(info,'CPUSet')
        check(len(assigned)==2 and len(set(assigned))==2 and set(assigned)<=allowed,
              'two distinct effective logical CPUs required')
    check(isinstance(info.get('MemTotal'),int) and info['MemTotal']>= 3800*1024*1024,
          'standard-capacity host required; 2 GiB is not qualified')
    warnings=info.get('Warnings') or []
    check(not any('pids' in str(x).lower() or 'memory limit' in str(x).lower() or
                  'swap limit' in str(x).lower() for x in warnings), 'conflicting Docker capability warning')

def check(ok, why):
    if not ok:
        raise SystemExit('REFUSE: '+why)

def h(b):
    return hashlib.sha256(b).hexdigest()

def source_egress_contract(cmp, enabled):
    services=cmp['services']
    networks=cmp['networks']
    memberships=services['app'].get('networks') or {}
    expected={'private','loopback_edge'}
    if enabled:
        expected.add('source_egress')
    check(set(memberships)==expected, 'App network mismatch')
    for name, svc in services.items():
        if name!='app':
            check('source_egress' not in (svc.get('networks') or {}), 'App-only source egress violation')
    if not enabled:
        check('source_egress' not in networks, 'source egress not explicitly selected')
        return
    net=networks.get('source_egress') or {}
    opt=net.get('driver_opts') or {}
    check(net.get('driver')=='bridge' and not net.get('external') and not net.get('internal')
          and not net.get('enable_ipv6') and opt.get('com.docker.network.bridge.enable_ip_masquerade')=='true'
          and opt.get('com.docker.network.bridge.enable_icc')=='false'
          and opt.get('com.docker.network.bridge.gateway_mode_ipv4')=='nat','source egress network contract mismatch')
    priorities={k:int((v or {}).get('gw_priority',0)) for k,v in memberships.items()}
    check(priorities=={'private':-1,'loopback_edge':0,'source_egress':100},'source egress default gateway drift')
    app=services['app']
    check(app.get('network_mode') not in ('host','none') and not app.get('dns') and not app.get('extra_hosts'),
          'unexpected egress DNS or host-network mode')
    check(not any(k.upper() in ('HTTP_PROXY','HTTPS_PROXY','ALL_PROXY','NO_PROXY') for k in (app.get('environment') or {})),
          'unexpected proxy environment')

def main():
 p=argparse.ArgumentParser(description='Check fixed YLReader RC images and Compose config; never pulls or starts containers.')
 p.add_argument('--env-file',required=True,type=pathlib.Path);p.add_argument('--archive',required=True,type=pathlib.Path);p.add_argument('--sha256',required=True)
 p.add_argument('--docker-cli',help='absolute path to a root-owned Docker CLI')
 p.add_argument('--profile',choices=('standard','cpuset'),default='standard')
 p.add_argument('--project-name',required=True)
 p.add_argument('--enable-source-egress',action='store_true',help='explicit App-only IPv4 source internet access; default off')
 p.add_argument('--worker-cpus',help='two distinct CPU numbers, comma separated, for the cpuset profile')
 p.add_argument('--check-loaded',action='store_true',help='Also check four pre-pulled linux/amd64 images')
 a=p.parse_args()
 root=pathlib.Path(__file__).resolve().parent
 def config():
  check(re.fullmatch('[0-9a-f]{64}',a.sha256) and h(a.archive.read_bytes())==a.sha256,'archive SHA256 mismatch')
  with zipfile.ZipFile(a.archive) as z:
   check(z.testzip() is None and len(z.namelist())==len(set(z.namelist())) and all(pathlib.PurePosixPath(n).name==n for n in z.namelist()),'archive members')
   sums=(root/'SHA256SUMS').read_text().splitlines()
   files={n for n in z.namelist() if n!='SHA256SUMS'}
   check(set(z.namelist())=={f.name for f in root.iterdir() if f.is_file() and not f.is_symlink()},'extracted package does not match archive')
   check(z.read('SHA256SUMS')==(root/'SHA256SUMS').read_bytes(),'checksum list mismatch')
   for line in sums:
    digest,sep,n=line.partition('  ')
    check(sep and n in files and re.fullmatch('[0-9a-f]{64}',digest),'checksum entry')
    check(h(z.read(n))==digest and h((root/n).read_bytes())==digest,'content mismatch: '+n)
    files.remove(n)
   check(not files,'missing checksum entries')
  f=a.env_file.absolute()
  check(f.is_file() and not f.is_symlink() and f.stat().st_uid==os.getuid() and stat.S_IMODE(f.stat().st_mode)&0o077==0,'private 0600 .env required')
  allowed={x.partition('=')[0] for x in (root/'env.example').read_text().splitlines() if x.startswith('YLREADER_')}
  values={}
  for l in f.read_text().splitlines():
   if not l.strip() or l.lstrip().startswith('#'):continue
   k,sep,v=l.partition('=')
   check(sep and k in allowed and k not in values and re.fullmatch(r'[A-Za-z0-9_./:@+=\-]+',v) is not None,'invalid, duplicate or unknown environment entry')
   values[k]=v
  check(set(values)==allowed,'missing required settings')
  for k in ['YLREADER_PG_BOOTSTRAP_PASSWORD','YLREADER_MIGRATOR_PASSWORD','YLREADER_APP_PASSWORD','YLREADER_VALKEY_PASSWORD','YLREADER_SEED_PASSWORD']:
   check(len(values[k])>=24 and re.fullmatch('[A-Za-z0-9_-]+',values[k]) is not None,'use at least 24 URL-safe characters for '+k)
  check(len(base64.b64decode(values['YLREADER_HEADER_KEY'],validate=True))==32,'book-source header key must encode 32 bytes')
  secret_keys=['YLREADER_PG_BOOTSTRAP_PASSWORD','YLREADER_MIGRATOR_PASSWORD','YLREADER_APP_PASSWORD','YLREADER_VALKEY_PASSWORD','YLREADER_HEADER_KEY','YLREADER_SEED_PASSWORD']
  check(len({values[k] for k in secret_keys})==len(secret_keys),'use six distinct secrets')
  u=urllib.parse.urlsplit(values['YLREADER_V2_ORIGIN'])
  check(u.scheme=='https' and u.hostname and not u.username and not u.password and u.path == '' and not u.query and not u.fragment,'trusted HTTPS origin required')
  check(1<=int(values['YLREADER_V2_HTTPS_PORT'])<=65535 and values['YLREADER_V2_TLS_DIR'].startswith('/'),'loopback HTTPS port / absolute TLS directory')
  net=ipaddress.ip_network(values['YLREADER_V2_SUBNET'])
  addr=[ipaddress.ip_address(values[x]) for x in ['YLREADER_V2_PG_IP','YLREADER_V2_VALKEY_IP']]
  check(net.version==4 and any(net.subnet_of(ipaddress.ip_network(n)) for n in ('10.0.0.0/8','172.16.0.0/12','192.168.0.0/16')) and len(set(addr))==2 and all(v in net and v not in (net.network_address,net.broadcast_address) for v in addr),'private IPv4 subnet/addresses')
  ids=json.loads((root/'IMAGE-IDENTITIES.json').read_text())['images']
  expected={'app':'ghcr.io/dgulan/ylreader','worker':'ghcr.io/dgulan/ylreader-worker','pg':'docker.io/library/postgres','valkey':'docker.io/valkey/valkey'}
  for role,image in ids.items():
   check(re.fullmatch(re.escape(expected[role])+'@sha256:[0-9a-f]{64}',image['ref']) is not None,'floating or wrong image: '+role)
  check(set(ids) == set(expected), 'missing or extra fixed image roles')
  check(re.fullmatch(r'[a-z][a-z0-9_-]{0,39}',a.project_name), 'invalid project name')
  docker=docker_local(a.docker_cli)
  env={'PATH':'/usr/bin:/bin:/usr/local/bin','HOME':str(pathlib.Path.home()),'COMPOSE_DISABLE_ENV_FILE':'1','LC_ALL':'C.UTF-8'}
  def run(args, label, as_json=True):
   r=subprocess.run(docker+args,env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=35)
   check(r.returncode==0,label)
   return json.loads(r.stdout) if as_json else r.stdout.decode().strip()
  version=run(['version','--format','{{json .Server}}'],'Docker server unavailable')
  api=numeric_version(version.get('ApiVersion'))
  check(api >= (1,43),'Docker API below supported floor')
  info=run(['info','--format','{{json .}}'],'Docker host capabilities unavailable')
  assigned=[]
  if a.profile=='cpuset':
   check(a.worker_cpus is not None and re.fullmatch(r'[0-9]+,[0-9]+',a.worker_cpus),'supply two CPU numbers')
   assigned=list(map(int,a.worker_cpus.split(',')))
   env.update(WORKER1_CPU=str(assigned[0]),WORKER2_CPU=str(assigned[1]))
  else:
   check(a.worker_cpus is None,'worker-cpus only applies to cpuset profile')
  available=set(os.sched_getaffinity(0))
  if a.profile=='cpuset':
   available &= cpu_set(pathlib.Path('/sys/devices/system/cpu/online').read_text().strip())
  admission(info,a.profile,assigned,available)
  eng=re.match(r'^([0-9]+)\.([0-9]+)\.',version.get('Version',''))
  check(eng and tuple(map(int,eng.groups())) >= (28,0),
        'old Engine loopback exposure not qualified; do not start this package')
  for object_type in ('container','network','volume'):
   names=run([object_type,'ls']+(['-a'] if object_type=='container' else [])+
             ['--filter','label=com.docker.compose.project='+a.project_name,'-q'],'cannot verify project isolation',False)
   check(not names,'Compose project already has resources; use a new project')
  import socket
  with socket.socket() as probe:
   probe.bind(('127.0.0.1',int(values['YLREADER_V2_HTTPS_PORT'])))
  requested=[net]
  for network_id in run(['network','ls','-q'],'cannot enumerate local Docker networks',False).splitlines():
   rows=run(['network','inspect','--format','{{json .IPAM.Config}}',network_id],'cannot inspect local Docker network')
   for row in rows or []:
    if row.get('Subnet'):
     existing=ipaddress.ip_network(row['Subnet'],strict=False)
     check(not any(n.version==existing.version and n.overlaps(existing) for n in requested),'subnet conflicts with existing Docker network')
  cmd=['compose','--project-name',a.project_name,'--env-file',str(f),'-f',str(root/('compose.yaml' if a.profile=='standard' else 'compose.cpuset.yaml'))]
  if a.enable_source_egress:
   ver=run(['compose','version','--short'],'cannot verify Compose version',False)
   version_match=re.fullmatch(r'v?([0-9]+)\.([0-9]+)\.([0-9]+)(?:[-+].+)?',ver)
   check(version_match and tuple(map(int,version_match.groups())) >= (2,33,1),'source egress requires Compose 2.33.1+ (gw_priority)')
   cmd+=['-f',str(root/'compose.source-egress.yaml')]
  cmp=run(cmd+['config','--format','json'],'Compose config rejected')
  roles={'app':'app','migrate':'app','worker1':'worker','worker2':'worker','permissions':'pg','pg':'pg','valkey':'valkey'}
  check(set(cmp['services'])==set(roles),'service topology changed')
  for k,s in cmp['services'].items():
   check(s['image']==ids[roles[k]]['ref'],'image digest mismatch: '+k)
   check(s.get('pull_policy')=='never' and not s.get('build') and not s.get('privileged'),'unexpected automatic pull/build or privileged service')
   check(str((s.get('labels') or {}).get('com.centurylinklabs.watchtower.enable'))=='false','automatic update label missing: '+k)
   if k.startswith('worker'):
    check(s.get('network_mode')=='none' and s.get('read_only') and s.get('user')=='10001:10001'
          and s.get('cap_drop')==['ALL'] and 'no-new-privileges:true' in s.get('security_opt',[])
          and int(s.get('pids_limit',0))==64 and int(s.get('mem_limit',0))==268435456
          and int(s.get('memswap_limit',0))==268435456, 'Worker isolation mismatch')
    if a.profile=='standard':
     check(float(s.get('cpus',0))==1 and not s.get('cpuset'),'Worker quota mismatch')
    else:
     check(float(s.get('cpus',0))==1 and cpu_set(str(s.get('cpuset')))=={assigned[int(k[-1])-1]}, 'Worker quota or cpuset mismatch')
    mounts=s.get('volumes') or []
    check(len(mounts)==1 and mounts[0].get('source')=='ipc'+k[-1] and mounts[0].get('target')=='/ipc',
          'Worker IPC mismatch')
   if k!='app':check(not s.get('ports'),'unexpected public service port')
  check(cmp['networks']['private']['internal'] is True,'missing private data network')
  for name in ('pg','valkey','migrate'):
   check(set(cmp['services'][name].get('networks') or {})=={'private'},'data/initialization network mismatch')
  source_egress_contract(cmp,a.enable_source_egress)
  check(int(cmp['services']['app'].get('pids_limit',0))==128 and
        int(cmp['services']['valkey'].get('pids_limit',0))==64,'App/Valkey PIDs limit mismatch')
  check(str(cmp['networks']['loopback_edge']['driver_opts']['com.docker.network.bridge.enable_ip_masquerade'])=='false',
        'unexpected outbound access in standard local install')
  tls=pathlib.Path(values['YLREADER_V2_TLS_DIR'])
  for name in ('ca.pem','fullchain.pem','key.pem'):
   path=tls/name
   check(path.is_file() and not path.is_symlink(),'TLS material missing or symbolic link')
  check(not (tls/'key.pem').stat().st_mode & 0o037,'TLS key permissions too broad')
  def ssl(args):
   z=subprocess.run(['/usr/bin/openssl']+args,env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=12)
   check(z.returncode==0,'certificate, trust, SAN or private-key validation failed')
   return z.stdout
  full,ca,key=(str(tls/x) for x in ('fullchain.pem','ca.pem','key.pem'))
  try:
   ipaddress.ip_address(u.hostname)
   san='-verify_ip'
  except ValueError:
   san='-verify_hostname'
  for flag,host in ((san,u.hostname),('-verify_ip','127.0.0.1')):
   ssl(['verify','-purpose','sslserver','-CAfile',ca,'-untrusted',full,flag,host,full])
  check(ssl(['x509','-in',full,'-pubkey','-noout'])==ssl(['pkey','-in',key,'-passin','pass:','-pubout']),
        'TLS certificate and private key differ')
  ports=cmp['services']['app'].get('ports') or []
  check(ports and all(x.get('host_ip')=='127.0.0.1' for x in ports),'App listener is not loopback only')
  if a.check_loaded:
   for role,image in ids.items():
    legacy=api < (1,49)
    selector=[] if legacy else ['--platform','linux/amd64']
    entries=run(['image','inspect']+selector+[image['ref']],'cannot read fixed loaded image: '+role)
    check(isinstance(entries,list) and len(entries)==1,'ambiguous loaded image: '+role)
    verify_loaded(entries[0],image,role,legacy)
  print('LOCAL_INSTALL_PREFLIGHT_PASS; no container started')
 try:
  config()
 except (OSError, ValueError, TypeError, AttributeError, KeyError, zipfile.BadZipFile, subprocess.SubprocessError):
  raise SystemExit('REFUSE: invalid package, unavailable port, or invalid local config')

if __name__ == '__main__':
 main()
