#!/usr/bin/env python3
"""One persistent mode selection for preflight, install and maintenance."""
import argparse
import os
import pathlib
import re


def read_config(root, path):
    f = path.absolute()
    if not (f.is_file() and not f.is_symlink() and f.stat().st_uid == os.getuid()
            and f.stat().st_mode & 0o7777 == 0o600):
        raise ValueError('private 0600 .env required')
    declared = {x.partition('=')[0] for x in (root/'env.example').read_text().splitlines()
                if x.startswith('YLREADER_')}
    declared |= {'YLREADER_V2_ACCESS_MODE', 'YLREADER_V2_SOURCE_MODE'}
    values = {}
    for line in f.read_text().splitlines():
        if not line.strip() or line.lstrip().startswith('#'):
            continue
        key, sep, value = line.partition('=')
        if not sep or key not in declared or key in values or not re.fullmatch(r'[A-Za-z0-9_./:@+=\-]+', value):
            raise ValueError('unsafe, unknown, empty or duplicate .env entry')
        values[key] = value
    access = values.get('YLREADER_V2_ACCESS_MODE', 'dual')
    source = values.get('YLREADER_V2_SOURCE_MODE', 'enabled')
    if access not in ('dual', 'lan-only') or source not in ('enabled', 'disabled'):
        raise ValueError('invalid access or source mode')
    selectors = {'YLREADER_V2_ACCESS_MODE', 'YLREADER_V2_SOURCE_MODE'}
    public = {k for k in declared if k.startswith('YLREADER_V2_PUBLIC_')}
    egress = {'YLREADER_V2_EGRESS_SUBNET'}
    required = declared - selectors - public - egress
    if access == 'dual':
        required |= public
    if source == 'enabled':
        required |= egress
    if set(values) - selectors != required:
        raise ValueError('missing required or conflicting settings for selected network modes')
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
