import hashlib
import os
from pathlib import Path
import stat
import tempfile
import unittest
import warnings
import zipfile
from extract_install import extract,MEMBERS

class ExtractInstallTest(unittest.TestCase):
    def test_bound_paths_modes_and_authentication(self):
        with tempfile.TemporaryDirectory() as tmp:
            d=Path(tmp).resolve()
            z=d/'archive.zip'
            entries={k:b'fixture\n' for k in MEMBERS if k!='SHA256SUMS'}
            entries['SHA256SUMS']=''.join(hashlib.sha256(v).hexdigest()+'  '+k+'\n' for k,v in entries.items()).encode()
            def pack(override=None):
                with zipfile.ZipFile(z,'w') as f:
                    for k,b in entries.items():f.writestr(k,b)
                    if override:
                        with warnings.catch_warnings():
                            warnings.simplefilter('ignore',UserWarning)
                            f.writestr(override,b'x')
                return z.stat().st_size,hashlib.sha256(z.read_bytes()).hexdigest()
            size,h=pack()
            for umask in (0o077,0o022):
                u=os.umask(umask)
                try:
                    o=d/f'output-{umask}'
                    self.assertEqual(len(MEMBERS),extract(z,o,size,h))
                    self.assertEqual(stat.S_IMODE((o/'bootstrap-postgres.sh').stat().st_mode),0o644)
                    self.assertEqual(stat.S_IMODE(o.stat().st_mode),0o700)
                    self.assertEqual(stat.S_IMODE((o/'upgrade.py').stat().st_mode),0o600)
                    with self.assertRaises(FileExistsError):extract(z,o,size,h)
                finally:os.umask(u)
            with self.assertRaises(ValueError):extract(z,d/'bad',size,'a'*64)
            for k in ('../bad','/bad','upgrade.py'):
                sz,hh=pack(k)
                with self.assertRaises(ValueError):extract(z,d/'bad',sz,hh)
            inf=zipfile.ZipInfo('bootstrap-postgres.sh')
            inf.create_system=3
            inf.external_attr=(stat.S_IFLNK|0o777)<<16
            with zipfile.ZipFile(z,'w') as f:
                for k,b in entries.items():f.writestr(inf if k==inf.filename else k,b)
            with self.assertRaises(ValueError):extract(z,d/'bad',z.stat().st_size,hashlib.sha256(z.read_bytes()).hexdigest())
