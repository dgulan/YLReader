#!/usr/bin/env python3
"""One persistent mode selection for preflight, install and maintenance."""
import argparse
import os
import pathlib
import re
import stat


def private_bytes(path):
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), 'rb') as stream:
        info = os.fstat(stream.fileno())
        if not (stat.S_ISREG(info.st_mode) and info.st_uid == os.getuid()
                and stat.S_IMODE(info.st_mode) == 0o600 and info.st_nlink == 1):
            raise ValueError('private exclusive 0600 .env required')
        return stream.read()


def read_config(root, path, allow_legacy_valkey_cache=False):
    raw = private_bytes(path.absolute())
    declared = {x.partition('=')[0] for x in (root/'env.example').read_text().splitlines()
                if x.startswith('YLREADER_')}
    declared |= {'YLREADER_V2_ACCESS_MODE', 'YLREADER_V2_SOURCE_MODE', 'YLREADER_V2_COMPAT_MODE'}
    values = {}
    for line in raw.decode('utf-8').splitlines():
        if not line.strip() or line.lstrip().startswith('#'):
            continue
        key, sep, value = line.partition('=')
        if not sep or key not in declared or key in values or not re.fullmatch(r'[A-Za-z0-9_./:@+=\-]+', value):
            raise ValueError('unsafe, unknown, empty or duplicate .env entry')
        values[key] = value
    access = values.get('YLREADER_V2_ACCESS_MODE', 'dual')
    source = values.get('YLREADER_V2_SOURCE_MODE', 'enabled')
    compat = values.get('YLREADER_V2_COMPAT_MODE', 'modern')
    if access not in ('dual', 'lan-only') or source not in ('enabled', 'disabled') or compat not in ('modern', 'compat'):
        raise ValueError('invalid access, source or compat mode')
    selectors = {'YLREADER_V2_ACCESS_MODE', 'YLREADER_V2_SOURCE_MODE', 'YLREADER_V2_COMPAT_MODE'}
    public = {k for k in declared if k.startswith('YLREADER_V2_PUBLIC_')}
    egress = {'YLREADER_V2_EGRESS_SUBNET'}
    required = declared - selectors - public - egress
    if allow_legacy_valkey_cache and 'YLREADER_V2_VALKEY_CACHE_IP' not in values:
        required -= {'YLREADER_V2_VALKEY_CACHE_IP'}
    if access == 'dual':
        required |= public
    if source == 'enabled':
        required |= egress
    if set(values) - selectors != required:
        raise ValueError('missing required or conflicting settings for selected network modes')
    if compat == 'compat':
        files = ['compose.compat.yaml']
        if access == 'dual':
            files.append('compose.public.yaml')
        files.append('compose.source-egress-compat.yaml' if source == 'enabled' else 'compose.edge-compat.yaml')
    else:
        files = ['compose.yaml']
        if access == 'dual':
            files.append('compose.public.yaml')
        if source == 'enabled':
            files.append('compose.source-egress.yaml')
    return values, access, source, files


if __name__ == '__main__':
    parser = argparse.ArgumentParser(allow_abbrev=False)
    parser.add_argument('env_file', type=pathlib.Path)
    args = parser.parse_args()
    try:
        _, _, _, files = read_config(pathlib.Path(__file__).resolve().parent, args.env_file)
    except (OSError, ValueError) as exc:
        raise SystemExit(f'REFUSE: {exc}' if isinstance(exc, ValueError) else 'REFUSE: configuration unreadable')
    print('\n'.join(files))
