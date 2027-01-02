#!/usr/bin/env python3
import argparse,base64,hashlib,ipaddress,json,os,pathlib,re,socket,stat,subprocess,sys,zipfile
from urllib.parse import urlsplit
sys.dont_write_bytecode=True
from install_plan import read_config
def verify_loaded(x,image,role):
 check(x.get('Os')=='linux' and x.get('Architecture')=='amd64' and x.get('RootFS',{}).get('Layers')==image['diff_ids'],'loaded image content/platform mismatch: '+role)
 # Containerd Engine may report its index/manifest ID; classic Engine reports config ID.
 refs=x.get('RepoDigests') or []
 check(isinstance(refs,list),'loaded repository digest list required: '+role)
 check(image['ref'] in refs or (role=='pg' and image['ref'].replace('docker.io/library/','') in refs) or (role=='valkey' and image['ref'].replace('docker.io/','') in refs),'loaded repository digest mismatch: '+role)
 # If provided by the engine, the platform image descriptor must also match.
 desc=x.get('Descriptor') or {}
 if desc.get('mediaType') in ('application/vnd.oci.image.manifest.v1+json','application/vnd.docker.distribution.manifest.v2+json'):
  check(desc.get('digest')==image['platform_manifest'],'loaded platform manifest mismatch: '+role)
 elif x.get('Id')==image['config_digest']:
  pass
 else:
  check(False,'loaded image manifest or classic config identity missing: '+role)
 # image inspect uses the exact digest reference; its RepoDigests, platform and DiffIDs are mandatory.

p=argparse.ArgumentParser(allow_abbrev=False,description='Check fixed YLReader RC images and Compose config; never pulls or starts containers.')
p.add_argument('--env-file',required=True,type=pathlib.Path);p.add_argument('--archive',required=True,type=pathlib.Path);p.add_argument('--sha256',required=True)
p.add_argument('--check-loaded',action='store_true',help='Also check four pre-pulled linux/amd64 images')
p.add_argument('--project-name',default='ylreader-v2-rc2')
root=pathlib.Path(__file__).resolve().parent
def check(ok,why):
 if not ok: raise SystemExit('REFUSE: '+why)
def h(b):return hashlib.sha256(b).hexdigest()

def rfc1918(addr):
 return addr.version==4 and any(addr in ipaddress.ip_network(n) for n in ('10.0.0.0/8','172.16.0.0/12','192.168.0.0/16'))

def json_cmd(cmd,env,failure='local network inventory unavailable'):
 r=subprocess.run(cmd,env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=20)
 check(r.returncode==0,failure)
 return json.loads(r.stdout)

def daemon_api_version(docker,env,failure='Docker Engine API version unavailable'):
 try:
  version=json_cmd(docker+['version','--format','{{json .Server.APIVersion}}'],env,failure)
 except (ValueError,OSError,subprocess.SubprocessError):
  raise SystemExit('REFUSE: '+failure) from None
 check(isinstance(version,str) and re.fullmatch(r'[1-9][0-9]*\.(?:0|[1-9][0-9]*)',version) is not None,failure)
 return tuple(map(int,version.split('.')))

def find_bin(candidates, default):
 for candidate in candidates:
  if os.path.isfile(candidate) and os.access(candidate, os.X_OK):
   return candidate
 return default

def find_docker_bin():
 return find_bin(('/usr/bin/docker', '/usr/local/bin/docker', '/var/packages/ContainerManager/target/usr/bin/docker'), '/usr/bin/docker')

def find_ip_bin():
 return find_bin(('/usr/sbin/ip', '/sbin/ip', '/usr/bin/ip', '/bin/ip'), '/usr/sbin/ip')

def find_openssl_bin():
 return find_bin(('/usr/bin/openssl', '/usr/local/bin/openssl', '/bin/openssl'), '/usr/bin/openssl')

def check_daemon_api(docker,env,require_gw_priority=False,compat=False):
 # Modern mode requires Engine 25.0+ (API 1.44) or 28.0+ (API 1.48 for gw_priority).
 # Compat mode gates on Daemon API >= 1.43 (Docker 24.0.x; verified baseline Synology DSM 7.x / Docker 24.0.2).
 if compat:
  minimum=(1,43)
  failure='Docker Engine API >= 1.43 required (Docker 24.0.x; verified baseline 24.0.2)'
 else:
  minimum=(1,48) if require_gw_priority else (1,44)
  failure=('Docker Engine API >= 1.48 required for source egress gw_priority' if require_gw_priority else
           'Docker Engine API >= 1.44 required for healthcheck.start_interval')
 version=daemon_api_version(docker,env,failure)
 check(version>=minimum,failure)
 return version

def image_inspect_args(docker,env,ref,api_version=None):
 if api_version is None:api_version=daemon_api_version(docker,env)
 return docker+['image','inspect']+(['--platform','linux/amd64'] if api_version>=(1,49) else [])+[ref]

def compose_version(docker,env,failure='Docker Compose v2 or newer required'):
 try:
  result=subprocess.run(docker+['compose','version','--short'],env=env,capture_output=True,timeout=20)
  check(result.returncode==0,failure)
  version=result.stdout.decode('ascii').strip()
  match=re.fullmatch(r'v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[A-Za-z0-9.-]+)?(?:\+[A-Za-z0-9.-]+)?',version)
  check(match is not None,failure)
  return tuple(map(int,match.groups()))
 except (ValueError,OSError,subprocess.SubprocessError):
  raise SystemExit('REFUSE: '+failure) from None

def check_compose_version(docker,env,require_gw_priority=False,compat=False):
 if compat:
  minimum=(2,20,0)
  failure='Docker Compose >= 2.20.0 required for compatibility mode'
 else:
  minimum=(2,33,1) if require_gw_priority else (2,20,2)
  failure=('Docker Compose >= 2.33.1 required for source egress gw_priority' if require_gw_priority else
           'Docker Compose >= 2.20.2 required for healthcheck.start_interval')
 version=compose_version(docker,env,failure)
 check(version>=minimum,failure)
 return version

def check_port_available(lan,port):
 # Bind only; never listen or send traffic. Both addresses must be available concurrently.
 try:
  with socket.socket() as one, socket.socket() as two:
   one.bind(('127.0.0.1',port))
   two.bind((str(lan),port))
  return True
 except OSError:
  return False

def check_bind_port_available(ip,port):
 try:
  with socket.socket() as sock:sock.bind((str(ip),port))
  return True
 except OSError:
  return False

def missing_image_refs(ref):
 refs=[ref]
 if ref.startswith('docker.io/library/'):
  refs.append(ref.removeprefix('docker.io/library/'))
  refs.append(ref.removeprefix('docker.io/'))
 elif ref.startswith('docker.io/'):
  refs.append(ref.removeprefix('docker.io/'))
 return refs

def inspect_image(docker,env,ref,api_version):
 try:
  args=image_inspect_args(docker,env,ref,api_version)
  v=subprocess.run(args,env=env,capture_output=True,timeout=30)
  if v.returncode and '--platform' in args:
   err=v.stderr.decode('utf-8','replace').strip()
   if re.search(r'(?:unknown flag:\s*--platform|platform.*(?:not supported|unsupported|containerd|multi-platform)|(?:containerd|multi-platform).*platform)',err,re.I):
    v=subprocess.run(docker+['image','inspect',ref],env=env,capture_output=True,timeout=30)
  if v.returncode:
   # Only the daemon's explicit missing-image response permits a pull.
   error=v.stderr.decode('utf-8','replace').strip()
   image='(?:'+'|'.join(re.escape(r) for r in missing_image_refs(ref))+')'
   missing=rf'(?:Error: No such image: {image}|Error response from daemon: (?:No such image: {image}|image {image} not found))'
   if v.returncode==1 and v.stdout.strip() in (b'',b'[]') and re.fullmatch(missing,error):
    return None
   check(False,'Docker image inspection unavailable')
  entries=json.loads(v.stdout)
  check(isinstance(entries,list) and len(entries)==1 and isinstance(entries[0],dict),'Docker image inspection invalid')
  return entries[0]
 except (ValueError,TypeError,AttributeError,KeyError,OSError,subprocess.SubprocessError):
  raise SystemExit('REFUSE: Docker image inspection unavailable') from None

def inspect_loaded_roles(docker,env,images,api_version=None):
 if api_version is None:api_version=daemon_api_version(docker,env)
 ready=[]
 for role in ('app','worker','pg','valkey'):
  image=images[role]
  entry=inspect_image(docker,env,image['ref'],api_version)
  if entry is None:continue
  try:
   verify_loaded(entry,image,role)
  except (ValueError,TypeError,AttributeError,KeyError):
   raise SystemExit('REFUSE: loaded image identity invalid: '+role) from None
  ready.append(role)
 return ready

def check_healthcheck_render(model,compat=False):
 # A parser which silently drops required healthcheck fields is not qualified.
 services=model.get('services') if isinstance(model,dict) else None
 check(isinstance(services,dict),'Compose healthcheck render unavailable')
 for role,period,timeout,retries in (('pg','30s','2s',4),('valkey','20s','2s',3),('valkey-cache','20s','2s',3),('app','30s','4s',3)):
  service=services.get(role)
  hc=service.get('healthcheck') if isinstance(service,dict) else None
  if compat:
   check(isinstance(hc,dict) and not hc.get('disable') and
         not hc.get('start_interval') and hc.get('interval') in ('10s','15s') and
         hc.get('start_period')==period and hc.get('timeout')==timeout and hc.get('retries')==retries,
         'Compose must preserve approved compatibility healthcheck settings: '+role)
  else:
   check(isinstance(hc,dict) and not hc.get('disable') and
         hc.get('start_interval')=='2s' and hc.get('interval')=='15s' and
         hc.get('start_period')==period and hc.get('timeout')==timeout and hc.get('retries')==retries,
         'Compose must support and preserve healthcheck.start_interval and approved healthcheck settings: '+role)

def _parse_text_links(link_text,addr_text):
 links={}
 for line in link_text.splitlines():
  m=re.match(r'^\s*\d+:\s+([^:@]+)(?:@[^:]+)?:\s+<([^>]*)>\s+(.*)$',line)
  if not m:continue
  ifname,flag_str,rest=m.groups()
  flags=[x for x in flag_str.split(',') if x]
  link_type='ether' if 'link/ether' in rest else ('loopback' if 'link/loopback' in rest else 'other')
  master_m=re.search(r'\bmaster\s+(\S+)',rest)
  kind_m=re.search(r'\b(veth|bridge|tun|tap|macvlan|ipvlan|wireguard|bond|openvswitch)\b',rest)
  entry={'ifname':ifname,'flags':flags,'link_type':link_type,'addr_info':[]}
  if master_m:entry['master']=master_m.group(1)
  if kind_m:entry['linkinfo']={'info_kind':kind_m.group(1)}
  links[ifname]=entry
 for line in addr_text.splitlines():
  m=re.match(r'^\s*\d+:\s+(\S+)\s+inet\s+(\d+\.\d+\.\d+\.\d+)/(\d+)\b(.*)$',line)
  if not m:continue
  ifname,local_ip,prefix,rest=m.groups()
  scope_m=re.search(r'\bscope\s+(\S+)',rest)
  info={'local':local_ip,'prefixlen':int(prefix),'scope':scope_m.group(1) if scope_m else 'global'}
  if 'tentative' in rest:info['tentative']=True
  if 'deprecated' in rest:info['deprecated']=True
  entry=links.setdefault(ifname,{'ifname':ifname,'flags':['UP'],'link_type':'ether','addr_info':[]})
  entry['addr_info'].append(info)
 return list(links.values())

def _parse_text_routes(route_text):
 routes=[]
 for line in route_text.splitlines():
  parts=line.split()
  if not parts:continue
  first=parts[0]
  if first in ('local','broadcast','unreachable','blackhole','prohibit','throw'):
   if len(parts)>1:first=parts[1]
   else:continue
  routes.append({'dst':first})
 return routes

def host_inputs(docker,env):
 r=subprocess.run(docker+['network','ls','-q','--no-trunc'],env=env,capture_output=True,text=True,timeout=20)
 check(r.returncode==0,'local Docker network inventory unavailable')
 ids=r.stdout.split()
 ip_bin=find_ip_bin()
 try:
  links=json_cmd([ip_bin,'-j','-4','-details','address','show'],env)
  routes=json_cmd([ip_bin,'-j','-4','route','show','table','all'],env)
 except (SystemExit,ValueError):
  link_t=subprocess.run([ip_bin,'-o','-d','link','show'],env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=20)
  if link_t.returncode!=0:
   link_t=subprocess.run([ip_bin,'-o','link','show'],env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=20)
  addr_t=subprocess.run([ip_bin,'-o','-4','addr','show'],env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=20)
  route_t=subprocess.run([ip_bin,'-4','route','show'],env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=20)
  check(link_t.returncode==0 and addr_t.returncode==0 and route_t.returncode==0,'local network inventory unavailable')
  links=_parse_text_links(link_t.stdout.decode('utf-8','replace'),addr_t.stdout.decode('utf-8','replace'))
  routes=_parse_text_routes(route_t.stdout.decode('utf-8','replace'))
 return (links,routes,json_cmd(docker+['network','inspect',*ids],env) if ids else [])

def direct_routing_guard():
 # The live daemon may have started with an alternate configuration; an
 # operator must also verify the effective policy and upstream boundary.
 for path in (pathlib.Path('/etc/docker/daemon.json'), pathlib.Path('/var/packages/ContainerManager/etc/dockerd.json')):
  if path.exists():
   check(not json.loads(path.read_text()).get('allow-direct-routing',False),'daemon config enables direct routing')
 seen=0
 for pid in pathlib.Path('/proc').glob('[0-9]*'):
  try:
   if (pid/'comm').read_text().strip() not in ('dockerd','synodockerd'):continue
   args=(pid/'cmdline').read_bytes().decode().split('\0')
  except (FileNotFoundError,ProcessLookupError):continue
  if not args or not args[0]:continue
  seen+=1
  check(not any(x=='--allow-direct-routing' or x.startswith('--allow-direct-routing=') and x!='--allow-direct-routing=false' for x in args),'daemon flags enable direct routing')
  for i,arg in enumerate(args):
   if arg=='--config-file' or arg.startswith('--config-file='):
    custom=pathlib.Path(arg.partition('=')[2] if '=' in arg else args[i+1])
    check(custom.is_absolute() and not json.loads(custom.read_text()).get('allow-direct-routing',False),'alternate Docker configuration does not qualify')
 check(seen==1,'cannot uniquely observe local Docker daemon')

def canonical_lan_name(name):
 labels=name.split('.')
 return (len(name)<=253 and len(labels)>1 and
         all(re.fullmatch(r'[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?',label) for label in labels) and
         not labels[-1].isdigit() and not labels[-1].startswith('0x'))

def resolve_lan(name,lan):
 answers={x[4][0] for x in socket.getaddrinfo(name,None,type=socket.SOCK_STREAM)}
 check(answers=={str(lan)},'LAN hostname must resolve exclusively to selected LAN IPv4 on host')

def check_host(lan,port,net,egress,docker,env,public_port,lan_name):
 if lan_name!=str(lan):resolve_lan(lan_name,lan)
 direct_routing_guard()
 links,routes,nets=host_inputs(docker,env)
 docker_subnets=[ipaddress.ip_network(i['Subnet'],strict=False) for n in nets for i in (n.get('IPAM',{}).get('Config') or []) if i.get('Subnet') and ':' not in i['Subnet']]
 check(not any(lan in n for n in docker_subnets),'LAN bind belongs to a Docker network')
 matches=[(dev,ipaddress.ip_interface(f"{i['local']}/{i['prefixlen']}").network) for dev in links for i in dev.get('addr_info',[]) if i.get('local')==str(lan) and i.get('scope')=='global' and not i.get('tentative') and not i.get('deprecated') and 'UP' in dev.get('flags',[]) and 'LOOPBACK' not in dev.get('flags',[]) and dev.get('link_type')=='ether']
 check(len(matches)==1,'LAN bind is not one active local IPv4 interface address')
 _,ln=matches[0]
 check(ln.prefixlen<=30 and lan not in (ln.network_address,ln.broadcast_address),'LAN must be a unicast host in a subnet')
 occupied=docker_subnets+[ln]+[ipaddress.ip_network(x['dst'],strict=False) for x in routes if x.get('dst') not in (None,'default','0.0.0.0/0')]
 for n in [net]+([egress] if egress is not None else []):
  check(not any(n.overlaps(x) for x in occupied),'project subnet conflicts with local network/route')
 # Bind-only availability checks: no TCP listen and no traffic.
 check(check_port_available(lan,port),'LAN HTTPS port unavailable')
 if public_port is not None:
  with socket.socket() as public:public.bind((str(lan),public_port))

def check_tls(tls,names,env):
 check(tls.is_absolute() and tls.is_dir() and not tls.is_symlink() and tls==tls.resolve(),'TLS directory must be a real absolute directory')
 files=[tls/n for n in ('fullchain.pem','ca.pem','key.pem')]
 check(all(x.is_file() and not x.is_symlink() and 0<x.stat().st_size<=1048576 for x in files),'TLS files must be bounded regular files')
 leaf,ca,key=map(str,files)
 ts=tls.stat(); ks=files[-1].stat()
 check(ts.st_mode&0o007==0 and not ts.st_mode&0o022 and ks.st_mode&0o037==0,'TLS directory and private key permissions too broad')
 check(ts.st_uid==10001 and (ts.st_mode&0o500)==0o500 or ts.st_gid==10001 and (ts.st_mode&0o050)==0o050,'TLS directory not accessible to App UID/GID')
 for path in files:
  v=path.stat()
  check(v.st_uid==10001 and v.st_mode&0o400 or v.st_gid==10001 and v.st_mode&0o040 or path!=files[-1] and v.st_mode&0o004,'TLS file not readable by App UID/GID')
 def openssl(*args):
  ret=subprocess.run([find_openssl_bin(),*args],env=env,stdin=subprocess.DEVNULL,capture_output=True,timeout=10)
  check(ret.returncode==0,'TLS identity, trust or key check failed')
  return ret.stdout
 entries={e.strip() for e in ' '.join(openssl('x509','-in',leaf,'-noout','-ext','subjectAltName').decode().splitlines()[1:]).split(',')}
 for name in names:
  try:
   ipaddress.IPv4Address(name)
  except ValueError:
   flag,entry='-verify_hostname','DNS:'+name
  else:
   flag,entry='-verify_ip','IP Address:'+name
  check(entry in entries,'TLS certificate lacks an exact required SAN')
  openssl('verify','-no-CAfile','-no-CApath','-no-CAstore','-CAfile',ca,'-untrusted',leaf,'-purpose','sslserver',flag,name,leaf)
 check(openssl('x509','-in',leaf,'-pubkey','-noout')==openssl('pkey','-in',key,'-passin','pass:','-pubout'),'TLS key and certificate do not match')

def exact_origin(value):
 parsed=urlsplit(value)
 host=parsed.hostname
 port=parsed.port or 443
 check(host and parsed.port!=0 and value=='https://'+host+((':'+str(port)) if port!=443 else ''),'canonical HTTPS Origin required')
 return host,port

def port_number(value):
 port=int(value)
 check(1<=port<=65535 and str(port)==value,'canonical HTTPS port required')
 return port

def verify_archive(root,archive,sha256):
 check(re.fullmatch('[0-9a-f]{64}',sha256) and h(archive.read_bytes())==sha256,'archive SHA256 mismatch')
 with zipfile.ZipFile(archive) as z:
  check(z.testzip() is None and len(z.namelist())==len(set(z.namelist())) and all(pathlib.PurePosixPath(n).name==n for n in z.namelist()),'archive members')
  sums=(root/'SHA256SUMS').read_text().splitlines()
  files={n for n in z.namelist() if n!='SHA256SUMS'}
  check(set(z.namelist())=={f.name for f in root.iterdir()} and all(f.is_file() and not f.is_symlink() for f in root.iterdir()),'extracted package does not match archive')
  check(z.read('SHA256SUMS')==(root/'SHA256SUMS').read_bytes(),'checksum list mismatch')
  for line in sums:
   digest,sep,n=line.partition('  ')
   check(sep and n in files and re.fullmatch('[0-9a-f]{64}',digest),'checksum entry')
   check(h(z.read(n))==digest and h((root/n).read_bytes())==digest,'content mismatch: '+n)
   files.remove(n)
  check(not files,'missing checksum entries')

def config():
 check(re.fullmatch(r"[a-z0-9][a-z0-9_-]*",a.project_name),"invalid project name")
 verify_archive(root,a.archive,a.sha256)
 f=a.env_file.absolute()
 try:
  values,access,source,plan=read_config(root,f)
 except ValueError as exc:raise SystemExit('REFUSE: '+str(exc)) from None
 enabled=source=='enabled'
 dual=access=='dual'
 compat=values.get('YLREADER_V2_COMPAT_MODE','modern')=='compat'
 for k in ['YLREADER_PG_BOOTSTRAP_PASSWORD','YLREADER_MIGRATOR_PASSWORD','YLREADER_APP_PASSWORD','YLREADER_VALKEY_PASSWORD','YLREADER_SEED_PASSWORD']:
  check(len(values[k])>=24 and re.fullmatch('[A-Za-z0-9_-]+',values[k]) is not None,'use at least 24 URL-safe characters for '+k)
 seed=values['YLREADER_SEED_PASSWORD']
 check(any(c.isupper() for c in seed) and any(c.islower() for c in seed) and any(c.isdigit() for c in seed),'YLREADER_SEED_PASSWORD character classes required')
 check(len(base64.b64decode(values['YLREADER_HEADER_KEY'],validate=True))==32,'book-source header key must encode 32 bytes')
 secret_keys=['YLREADER_PG_BOOTSTRAP_PASSWORD','YLREADER_MIGRATOR_PASSWORD','YLREADER_APP_PASSWORD','YLREADER_VALKEY_PASSWORD','YLREADER_HEADER_KEY','YLREADER_SEED_PASSWORD']
 check(len({values[k] for k in secret_keys})==len(secret_keys),'use six distinct secrets')
 lan=ipaddress.IPv4Address(values['YLREADER_V2_LAN_BIND_IP'])
 check(rfc1918(lan),'LAN bind must be RFC1918 IPv4')
 port=port_number(values['YLREADER_V2_HTTPS_PORT'])
 lan_name,lan_port=exact_origin(values['YLREADER_V2_ORIGIN'])
 check(lan_port==port,'LAN Origin port does not match LAN binding')
 if lan_name!=str(lan):
  check(canonical_lan_name(lan_name),'LAN Origin must use the selected IPv4 or a canonical DNS name')
 check(values['YLREADER_V2_LAN_BOUNDARY']=='confirmed','operator must verify LAN routing/firewall boundary')
 public_port=public_host=None
 if dual:
  public_host,_=exact_origin(values['YLREADER_V2_PUBLIC_ORIGIN'])
  external_ip=ipaddress.IPv4Address(public_host)
  check(external_ip.is_global and not external_ip.is_multicast and not external_ip.is_reserved,'public Origin requires a globally scoped unicast IPv4')
  public_port=port_number(values['YLREADER_V2_PUBLIC_HOST_PORT'])
  check(public_port!=port,'public NAT target port conflicts with LAN port')
  check(values['YLREADER_V2_PUBLIC_BOUNDARY']=='confirmed','operator must verify isolated public port-forward boundary')
  check(pathlib.Path(values['YLREADER_V2_TLS_DIR']).resolve()!=pathlib.Path(values['YLREADER_V2_PUBLIC_TLS_DIR']).resolve(),'public TLS directory must be separate')
 net=ipaddress.IPv4Network(values['YLREADER_V2_SUBNET'])
 addr=[ipaddress.IPv4Address(values[x]) for x in ['YLREADER_V2_PG_IP','YLREADER_V2_VALKEY_IP','YLREADER_V2_VALKEY_CACHE_IP']]
 check(rfc1918(net.network_address) and rfc1918(net.broadcast_address) and len(set(addr))==3 and all(v in net and v not in (net.network_address,net.broadcast_address,net.network_address+1) for v in addr),'private RFC1918 IPv4 subnet/addresses')
 egress=ipaddress.IPv4Network(values['YLREADER_V2_EGRESS_SUBNET']) if enabled else None
 if egress is not None:check(rfc1918(egress.network_address) and rfc1918(egress.broadcast_address) and egress.prefixlen<=29 and not net.overlaps(egress),'egress subnet must be disjoint RFC1918')
 book=json.loads((root/'IMAGE-IDENTITIES.json').read_text())
 check(book.get('phase')=='PUBLIC-RELEASE' and book.get('public_executable') is True,'final public installer required')
 ids=book['images']
 check(set(ids)=={'app','worker','pg','valkey'},'four fixed image roles required')
 app=ids['app']
 check(re.fullmatch('sha256:[a-f0-9]{64}',book.get('app_remote_digest','')) is not None and app.get('registry_tag_digest')==book['app_remote_digest'] and app.get('remote_equivalence_verified') is True and app['ref'].endswith('@'+app['platform_manifest']) and len(app['diff_ids'])==5,'verified registry App identity required')
 expected={'app':'ghcr.io/dgulan/ylreader','worker':'ghcr.io/dgulan/ylreader-worker','pg':'docker.io/library/postgres','valkey':'docker.io/valkey/valkey'}
 for role,image in ids.items():
  check(re.fullmatch(re.escape(expected[role])+'@sha256:[0-9a-f]{64}',image['ref']) is not None,'floating or wrong image: '+role)
 docker=[find_docker_bin(),'--host','unix:///var/run/docker.sock']
 env={'PATH':'/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin','HOME':str(pathlib.Path.home()),'COMPOSE_DISABLE_ENV_FILE':'1','LC_ALL':'C.UTF-8'}
 chain=sum((['-f',str(root/f)] for f in plan),[])
 cmd=docker+['compose','--project-name',a.project_name,'--env-file',str(f)]+chain+['config','--format','json']
 api_version=check_daemon_api(docker,env,enabled,compat=compat)
 check_compose_version(docker,env,enabled,compat=compat)
 cmp=json_cmd(cmd,env,'effective Compose render unavailable')
 check_healthcheck_render(cmp,compat=compat)
 roles={'app':'app','migrate':'app','worker1':'worker','worker2':'worker','permissions':'pg','pg':'pg','valkey':'valkey','valkey-cache':'valkey'}
 check(set(cmp['services'])==set(roles),'service topology changed')
 nets=cmp['networks']
 if compat:
  wanted={'private','source_egress'} if enabled else {'private','loopback_edge'}
 else:
  wanted={'private','loopback_edge'}|({'source_egress'} if enabled else set())
 check(set(nets)==wanted,'network set mismatch')
 for name,n in nets.items():
  check(n.get('name')==a.project_name+'_'+name and not n.get('external') and not n.get('enable_ipv6'),'network ownership or IPv6 mismatch')
 private=nets['private']
 check(private.get('internal') is True and private.get('driver','bridge')=='bridge' and not private.get('driver_opts') and private['ipam']['config']==[{'subnet':str(net)}],'private data network mismatch')
 if 'loopback_edge' in nets:
  edge=nets['loopback_edge']
  check(edge.get('driver')=='bridge' and not edge.get('internal') and edge.get('driver_opts')=={'com.docker.network.bridge.host_binding_ipv4':'127.0.0.1','com.docker.network.bridge.enable_ip_masquerade':'false','com.docker.network.bridge.enable_icc':'false'},'loopback edge isolation mismatch')
 if enabled:
  e=nets['source_egress']
  expected_egress_opts={'com.docker.network.bridge.enable_ip_masquerade':'true','com.docker.network.bridge.enable_icc':'false'}
  if not compat:
   expected_egress_opts['com.docker.network.bridge.gateway_mode_ipv4']='nat'
  check(e.get('driver')=='bridge' and e.get('internal') is not True and e['ipam']['config']==[{'subnet':str(egress)}] and e.get('driver_opts')==expected_egress_opts,'source egress settings mismatch')
 for k,s in cmp['services'].items():
  check(s['image']==ids[roles[k]]['ref'],'image digest mismatch: '+k)
  check(s.get('pull_policy')=='never' and not s.get('build') and not s.get('privileged'),'unexpected automatic pull/build or privileged service')
  check(s.get('restart','no')==('no' if k in {'migrate','permissions'} else 'unless-stopped'),'restart policy mismatch: '+k)
  n=s.get('networks') or {}
  check(not s.get('network_mode') or k in ('worker1','worker2','permissions') and s['network_mode']=='none','unexpected network mode')
  if k in ('worker1','worker2','permissions'):
   check(s.get('network_mode')=='none' and not n,'isolated service has network: '+k)
  if k.startswith('worker'):check(s.get('read_only') and s.get('user')=='10001:10001','Worker isolation mismatch')
  if k in ('pg','valkey','valkey-cache','migrate'):check(set(n)=={'private'},'non-App service escaped private network: '+k)
  if k in ('pg','valkey','valkey-cache'):
   ip_key={'pg':'YLREADER_V2_PG_IP','valkey':'YLREADER_V2_VALKEY_IP','valkey-cache':'YLREADER_V2_VALKEY_CACHE_IP'}[k]
   check((n['private'] or {}).get('ipv4_address')==values[ip_key],'data service address mismatch: '+k)
  if k!='app':check(not s.get('ports'),'unexpected public service port')
 ap=cmp['services']['app']
 ports=ap.get('ports') or []
 bindings={(ip,str(port),8443,'tcp','ingress') for ip in ('127.0.0.1',str(lan))}
 public={}
 if dual:
  bindings.add((str(lan),str(public_port),9443,'tcp','ingress'))
  public={'YLREADER_V2_PUBLIC_ORIGIN':values['YLREADER_V2_PUBLIC_ORIGIN'],
          'YLREADER_V2_PUBLIC_PORT':'9443','YLREADER_V2_PUBLIC_TLS_CERT':'/public-tls/fullchain.pem',
          'YLREADER_V2_PUBLIC_TLS_KEY':'/public-tls/key.pem','YLREADER_V2_PUBLIC_TLS_CA':'/public-tls/ca.pem'}
 check(len(ports)==len(bindings) and {(x.get('host_ip'),str(x.get('published')),x.get('target'),x.get('protocol'),x.get('mode')) for x in ports}==bindings,'App HTTPS bindings not exactly approved')
 ap_env=ap.get('environment',{})
 check({k:v for k,v in ap_env.items() if k.startswith('YLREADER_V2_PUBLIC_')}==public and not ap_env.get('YLREADER_V2_ADDITIONAL_ORIGINS'),'public listener environment not exactly approved')
 check(all(ap_env.get(k)==v for k,v in {
  'PORT':'8443','OPS_ADDR':'127.0.0.1:9090','YLREADER_V2_BIND':'0.0.0.0',
  'YLREADER_V2_ORIGIN':values['YLREADER_V2_ORIGIN'],'YLREADER_V2_TLS_CERT':'/tls/fullchain.pem',
  'YLREADER_V2_TLS_KEY':'/tls/key.pem','YLREADER_V2_READY_CA':'/tls/ca.pem',
  'YLREADER_V2_READY_URL':'https://127.0.0.1:8443/readyz'}.items()),'primary HTTPS or ops contract changed')
 tls_mounts={'/tls':values['YLREADER_V2_TLS_DIR']}
 if dual:tls_mounts['/public-tls']=values['YLREADER_V2_PUBLIC_TLS_DIR']
 actual_tls=[v for v in ap.get('volumes',[]) if v.get('target') in ('/tls','/public-tls')]
 check(len(actual_tls)==len(tls_mounts) and all(v.get('type')=='bind' and v.get('read_only') is True and v.get('source')==tls_mounts.get(v['target']) for v in actual_tls),'TLS mounts not exactly approved')
 actual={k:(v or {}).get('gw_priority',0) for k,v in cmp['services']['app']['networks'].items()}
 if compat:
  expected_app_nets={'private':0,'source_egress':0} if enabled else {'private':0,'loopback_edge':0}
 else:
  expected_app_nets={'private':-1,'loopback_edge':0,'source_egress':100} if enabled else {'private':0,'loopback_edge':0}
 check(actual==expected_app_nets,'App network attachments or gw_priority mismatch')
 check_tls(pathlib.Path(values['YLREADER_V2_TLS_DIR']),(lan_name,'127.0.0.1'),env)
 if dual:
  check_tls(pathlib.Path(values['YLREADER_V2_PUBLIC_TLS_DIR']),(public_host,),env)
 check_host(lan,port,net,egress,docker,env,public_port,lan_name)
 check(ap.get('read_only') and ap.get('user')=='10001:10001' and ap.get('cap_drop')==['ALL'],'App privilege contract changed')
 check(ap.get('environment',{}).get('YLREADER_V2_COVER_CACHE')=='1','cache variable missing')
 check(sum(x.get('target')=='/cover-cache' and x.get('source')=='cover_cache' and x.get('type')=='volume' for x in ap.get('volumes',[]))==1,'isolated cache volume required')
 check(not any(x.get('target')=='/cover-cache' and x.get('source')=='storage' for x in ap.get('volumes',[])),'cache aliases book storage')
 check(stat.S_IMODE((root/'bootstrap-postgres.sh').stat().st_mode)==0o644,'PostgreSQL bootstrap file must be mode 0644')
 if a.check_loaded:
  check(set(inspect_loaded_roles(docker,env,ids,api_version))==set(ids),'fixed image identity missing or mismatched')
 print('NET_DEFAULT_PREFLIGHT_PASS; no container started')
if __name__=='__main__':
 a=p.parse_args()
 try:config()
 except (OSError,ValueError,KeyError,zipfile.BadZipFile,subprocess.SubprocessError):raise SystemExit('REFUSE: invalid package or local config')

