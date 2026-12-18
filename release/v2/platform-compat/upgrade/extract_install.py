#!/usr/bin/env python3
"""Extract a separately approved A2 installation archive to a new private path."""
import argparse
import hashlib
import os
from pathlib import Path
import re
import stat
import tempfile
import zipfile

MEMBERS={
 'APP-ARCHIVE-IDENTITY.json','APP-ARCHIVE-LOCATION.txt','BACKUP-RECOVERY.md',
 'RC1-IDENTITIES.json','R1-APP-IDENTITY.json','README.md','bootstrap-postgres.sh',
 'compose.source-egress.yaml','config.example.json','target.compose.yaml',
 'test_upgrade_contract.py','test_extract_install.py','upgrade.py','upgrade_contract.py',
 'VERSIONED-HEALTH-PROBE.md','SOURCE-EGRESS-PERSISTENCE.md','LAN-PUBLIC-ACCESS-GUIDE.md',
 'extract_install.py','public_plan.py','A21-SOURCE-APP-IDENTITY.json','F5-OPERATOR.md','F5-SOURCE-APP-IDENTITY.json','F6-R1-OPERATOR.md','F6-R2-OPERATOR.md','F6-SOURCE-APP-IDENTITY.json','SHA256SUMS'
}

def verified(archive,size,sha):
    if not 0<size<=2**20 or not re.fullmatch(r'[a-f0-9]{64}',sha):
        raise ValueError('invalid approved archive identity')
    with archive.open('rb') as f:
        data=f.read(size+1)
    if len(data)!=size or hashlib.sha256(data).hexdigest()!=sha:
        raise ValueError('archive byte count or SHA256 mismatch')
    import io
    with zipfile.ZipFile(io.BytesIO(data)) as z:
        info=z.infolist()
        if len(info)!=len(MEMBERS) or set(x.filename for x in info)!=MEMBERS:
            raise ValueError('duplicate, unsafe, or unexpected ZIP path')
        if any(x.is_dir() or stat.S_IFMT(x.external_attr>>16) not in (0,stat.S_IFREG)
               or x.flag_bits&1 or x.file_size>2**20 for x in info) or sum(x.file_size for x in info)>4*2**20:
            raise ValueError('unsupported ZIP type or bounds')
        entries={x.filename:z.read(x) for x in info}
    expected={}
    for line in entries['SHA256SUMS'].decode('ascii').splitlines():
        h,sep,k=line.partition('  ')
        if not sep or not re.fullmatch(r'[a-f0-9]{64}',h) or k in expected or k not in MEMBERS-{'SHA256SUMS'}:
            raise ValueError('unsafe internal digest list')
        expected[k]=h
    if set(expected)!=MEMBERS-{'SHA256SUMS'} or any(hashlib.sha256(entries[k]).hexdigest()!=h for k,h in expected.items()):
        raise ValueError('internal ZIP digest mismatch')
    return entries

def extract(archive,out,size,sha):
    entries=verified(archive,size,sha)
    if out.parent.resolve(strict=True)!=out.parent or not out.is_absolute():
        raise ValueError('output requires a canonical existing parent')
    parent=out.parent.stat()
    if parent.st_uid!=os.geteuid() or parent.st_mode&0o022:
        raise ValueError('output parent must be owned and not writable by others')
    out.mkdir(mode=0o700)  # atomic no-clobber; rejects symlinks and directories
    dirfd=os.open(out,os.O_DIRECTORY|os.O_NOFOLLOW)
    try:
        for name,data in entries.items():
            mode=0o644 if name=='bootstrap-postgres.sh' else 0o600
            fd=os.open(name,os.O_WRONLY|os.O_CREAT|os.O_EXCL|os.O_NOFOLLOW,mode,dir_fd=dirfd)
            with os.fdopen(fd,'wb') as f:
                os.fchmod(f.fileno(),mode)
                f.write(data)
                f.flush()
                os.fsync(f.fileno())
        os.fsync(dirfd)
    finally:
        os.close(dirfd)
    return len(entries)

def main():
    os.umask(0o077)
    p=argparse.ArgumentParser()
    p.add_argument('archive',type=Path)
    p.add_argument('out',type=Path)
    p.add_argument('--bytes',required=True,type=int)
    p.add_argument('--sha256',required=True)
    a=p.parse_args()
    try:
        n=extract(a.archive,a.out,a.bytes,a.sha256)
    except (OSError,ValueError,zipfile.BadZipFile) as e:
        p.exit(3,'REFUSE: '+str(e)+'; do not use incomplete output\n')
    print(str(n)+' authenticated members; bootstrap mode 0644, all other files 0600')
if __name__=='__main__':
    main()
