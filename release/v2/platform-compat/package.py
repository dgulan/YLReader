#!/usr/bin/env python3
"""Build a separate compatibility installer from the immutable public RC.1 asset."""
import hashlib
import pathlib
import sys
import zipfile
SOURCE = '6f24117d132d36fe3c1806e189b6f610ed6cd81107fb589cde3dd9fb42129373'
def sha(data):
    return hashlib.sha256(data).hexdigest()
def main(source, dest):
    here = pathlib.Path(__file__).resolve().parent
    if source.stat().st_size != 20290 or sha(source.read_bytes()) != SOURCE:
        raise SystemExit('Wrong RC.1 source installer')
    with zipfile.ZipFile(source) as z:
        if z.testzip() is not None or len(set(z.namelist())) != len(z.namelist()):
            raise SystemExit('Invalid RC.1 installer')
        assets = {n:z.read(n) for n in z.namelist()}
    compose = assets['compose.yaml'].decode()
    if compose.count('    cpus: 1\n') != 1 or 'services:\n' not in compose:
        raise SystemExit('Unexpected RC.1 service structure')
    compose = compose.replace(
        'services:\n','x-manual-update: &manual-update\n  com.centurylinklabs.watchtower.enable: "false"\nservices:\n',1)
    service_block=compose.split('\nnetworks:',1)[0]
    for service in ('pg','valkey','permissions','migrate','worker1','worker2','app'):
        keys = [line+'\n' for line in service_block.splitlines() if line.startswith('  '+service+':')]
        if len(keys)!=1:
            raise SystemExit('Unexpected RC.1 service definition for '+service)
        compose = compose.replace(keys[0],keys[0]+'    labels: *manual-update\n',1)
    assets['compose.yaml'] = compose.encode()
    # Each generated file is complete: starting the default file alone never drops the quota.
    cpu = lambda n: ('    cpuset: "'+chr(36)+'{WORKER'+str(n)+'_CPU:?effective logical CPU required}"\n')
    cpuset = compose.replace('    cpus: 1\n','    cpus: 1\n'+cpu(1),1)
    worker2_prefix = '  worker2:\n    labels: *manual-update\n    <<: *worker\n'
    if cpuset.count(worker2_prefix) != 1:
        raise SystemExit('Worker2 override could not be applied')
    assets['compose.cpuset.yaml'] = cpuset.replace(worker2_prefix,worker2_prefix+cpu(2),1).encode()
    for name in ('preflight.py','INSTALL.md','FIELD-AND-ROLLBACK.md','SOURCE-MIGRATION.md','compose.source-egress.yaml','SOURCE-EGRESS.md'):
        assets[name] = (here/name).read_bytes()
    del assets['SHA256SUMS']
    assets['SHA256SUMS'] = ''.join(sha(v)+'  '+n+'\n' for n,v in sorted(assets.items())).encode()
    with zipfile.ZipFile(dest, 'x', zipfile.ZIP_DEFLATED, compresslevel=9) as z:
        for name, data in sorted(assets.items()):
            info=zipfile.ZipInfo(name)
            info.compress_type=zipfile.ZIP_DEFLATED
            info.external_attr=0o644<<16
            z.writestr(info,data)
    with zipfile.ZipFile(dest) as z:
        if z.testzip() is not None or set(z.namelist()) != set(assets):
            raise SystemExit('Candidate integrity failed')
    print(dest.name, dest.stat().st_size, sha(dest.read_bytes()))
if __name__ == '__main__':
    if len(sys.argv) != 3:
        raise SystemExit('Usage: package.py VERIFIED_RC1.zip NEW_CANDIDATE.zip')
    main(pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2]))
