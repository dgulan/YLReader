#!/usr/bin/env python3
"""Read-only F5 plan: generate an App-only Compose override on stdout.

No Docker writes, network requests, certificate generation or router operations.
The operator must freeze/compare the existing Compose chain separately.
"""
import argparse, ipaddress, json, os, pathlib, re, stat, subprocess, sys
from urllib.parse import urlsplit

def refuse(cond, msg):
    if not cond: raise ValueError(msg)

def ipv4(text):
    a=ipaddress.IPv4Address(text)
    refuse(str(a)==text, 'non-canonical IPv4')
    return a

def certificate_file(p, key=False):
    q=pathlib.Path(p)
    refuse(q.is_absolute() and q.resolve()==q and q.is_file(),'TLS material must be a canonical regular file')
    st=q.stat()
    refuse(st.st_uid in (0, os.geteuid()) and not st.st_mode & (0o027 if key else 0o022),'insecure TLS material ownership or mode')
    if key:
        refuse(st.st_gid==10001 and bool(st.st_mode & 0o040),'leaf key must be readable by App group 10001, not world-readable')
    return str(q)

def openssl(*argv, data=None):
    r=subprocess.run(['/usr/bin/openssl',*argv],input=data,stdout=subprocess.PIPE,stderr=subprocess.PIPE, timeout=10)
    refuse(r.returncode==0,'OpenSSL TLS material verification failed')
    return r.stdout

def plan(origin, bind, lan_origin, cert, key, ca=None, local_test=False):
    u=urlsplit(origin); host=ipv4(u.hostname or ''); addr=ipv4(bind)
    refuse(origin==f'https://{host}:{u.port}' and u.port is not None,'exact HTTPS IPv4 origin with port required')
    refuse(origin!=lan_origin, 'LAN and optional origins overlap')
    if local_test:
        refuse(host.is_loopback and addr.is_loopback, 'local qualification must use loopback only')
    else:
        refuse(u.port==8513 and host.is_global and not host.is_multicast, 'approved globally routed unicast IPv4 on port 8513 required')
        refuse(addr in ipaddress.IPv4Network('172.16.0.0/12') or addr in ipaddress.IPv4Network('10.0.0.0/8') or addr in ipaddress.IPv4Network('192.168.0.0/16'),'bind only the selected private LXC IPv4 address')
    cert,key=certificate_file(cert),certificate_file(key,True)
    if ca is not None:ca=certificate_file(ca)
    refuse(len({cert,key,*([ca] if ca else [])})==(3 if ca else 2),'TLS paths must be distinct')
    san=openssl('x509','-in',cert,'-noout','-ext','subjectAltName').decode()
    refuse(str(host) in re.findall(r'IP Address:([^,\s]+)',san),'exact IP SAN missing')
    openssl('x509','-in',cert,'-checkend','3600','-noout')
    refuse(openssl('x509','-in',cert,'-pubkey','-noout')==openssl('pkey','-in',key,'-pubout'),'certificate and key differ')
    a=['verify','-purpose','sslserver','-verify_ip',str(host),'-untrusted',cert]
    if ca:a+=['-CAfile',ca]
    openssl(*a,cert)
    leaf={'CERT':(cert,'leaf.pem'),'KEY':(key,'key.pem')}
    if ca:leaf['CA']=(ca,'ca.pem')
    env={'YLREADER_V2_PUBLIC_ORIGIN':origin,'YLREADER_V2_PUBLIC_PORT':'9443'}
    mounts=[]
    for ident,(source,name) in leaf.items():
        dest='/tls-f5/'+name
        env['YLREADER_V2_PUBLIC_TLS_'+ident]=dest
        mounts.append({'type':'bind','source':source,'target':dest,'read_only':True,'bind':{'create_host_path':False}})
    return {'services':{'app':{'ports':[{'host_ip':bind,'published':str(u.port),'target':9443,'protocol':'tcp'}],'volumes':mounts,'environment':env}}}

def main():
    p=argparse.ArgumentParser(description=__doc__)
    for k in ('origin','bind','lan-origin','cert','key'):p.add_argument('--'+k,required=True)
    p.add_argument('--ca');p.add_argument('--local-test',action='store_true')
    try:print(json.dumps(plan(**vars(p.parse_args())),indent=2))
    except (ValueError,OSError,subprocess.SubprocessError) as e:
        print('F5 plan refused: '+str(e),file=sys.stderr);return 3
    return 0

if __name__=='__main__':raise SystemExit(main())

