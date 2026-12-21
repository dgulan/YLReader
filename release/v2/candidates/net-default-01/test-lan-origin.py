#!/usr/bin/env python3
"""Offline test of the exact preflight LAN-origin check (no DNS or Docker)."""
import ast
import pathlib
import re
import sys
import unittest

source = pathlib.Path(sys.argv.pop(1))
module = ast.parse(source.read_text())
config = next(f for f in module.body if isinstance(f, ast.FunctionDef) and f.name == 'config')
clause, = (
    s for s in config.body
    if isinstance(s, ast.If)
    and ast.unparse(s.test) == 'lan_name != str(lan)'
    and 'LAN Origin must use' in ast.unparse(s)
)
block = compile(ast.Module(body=[clause], type_ignores=[]), str(source), 'exec')


def check(ok, reason):
    if not ok:
        raise ValueError(reason)


def validate(host):
    exec(block, {'re': re, 'lan': '192.168.250.44', 'lan_name': host, 'check': check})


class LANOrigin(unittest.TestCase):
    def test_ipv4_and_dns(self):
        for host in ('192.168.250.44', 'reader.fixture.example', '0xreader.fixture.example'):
            with self.subTest(host=host):
                validate(host)

    def test_numeric_or_hex_like_suffix(self):
        for host in ('reader.1234', 'reader.0xabc', 'reader.0xnotation'):
            with self.subTest(host=host), self.assertRaisesRegex(ValueError, 'LAN Origin'):
                validate(host)


if __name__ == '__main__':
    unittest.main()
