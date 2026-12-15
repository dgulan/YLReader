#!/usr/bin/env python3
"""Stage B local HTTPS/cookie smoke; never accepts remote endpoints or TLS bypass."""
import argparse
import contextlib
import getpass
import http.cookiejar
import json
import ssl
import urllib.error
import urllib.parse
import urllib.request


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def check(origin, ca, user, secret):
    origin_url = urllib.parse.urlsplit(origin)
    if (origin_url.scheme != 'https' or origin_url.hostname not in ('127.0.0.1', '::1')
            or not origin_url.port or origin_url.username is not None or origin_url.path
            or origin_url.query or origin_url.fragment):
        raise SystemExit('Expected an explicit loopback HTTPS origin and port.')
    opener = urllib.request.build_opener(
        urllib.request.ProxyHandler({}), NoRedirect(),
        urllib.request.HTTPSHandler(context=ssl.create_default_context(cafile=ca)),
        urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()),
    )
    account = device = None

    def send(path, method='GET', value=None, origin_header=None):
        headers = {}
        if method not in ('GET', 'HEAD'):
            headers.update({'X-YLReader-CSRF': '1', 'Origin': origin_header or origin})
        if account:
            headers['X-YLReader-Account'] = account
        if device:
            headers['X-YLReader-Session'] = device
        data = None
        if value is not None:
            headers['Content-Type'] = 'application/json'
            data = json.dumps(value).encode()
        req = urllib.request.Request(origin + path, method=method, headers=headers, data=data)
        try:
            resp = opener.open(req, timeout=6)
        except urllib.error.HTTPError as error:
            resp = error
        with contextlib.closing(resp):
            return resp.status, resp.headers, resp.read(1 << 20)

    def need(code, path, **kw):
        got, heads, body = send(path, **kw)
        if got != code:
            raise SystemExit(f'{path}: expected {code}, got {got}')
        return heads, body

    need(200, '/readyz')
    need(401, '/api/v1/books')
    need(403, '/api/v1/auth/login', method='POST', origin_header='https://foreign.invalid',
         value={'username': user, 'password': secret})
    hdr, raw = need(200, '/api/v1/auth/login', method='POST',
                    value={'username': user, 'password': secret})
    j = json.loads(raw)
    account, device = j['id'], hdr['X-YLReader-Session']
    if any(k in j for k in ('access_token', 'refresh_token')) or not device:
        raise SystemExit('Unexpected browser credential response.')
    attrs = hdr.get_all('Set-Cookie', [])
    if (len(attrs) != 1 or not attrs[0].startswith('__Host-ylreader_sid=')
            or not all(t in attrs[0] for t in ('HttpOnly', 'Secure', 'SameSite=Lax', 'Path=/'))
            or any(t in attrs[0] for t in ('Domain=', 'Expires=', 'Max-Age='))):
        raise SystemExit('Temporary cookie attributes did not match.')
    need(200, '/api/v1/auth/me')
    need(200, '/api/v1/books')
    need(200, '/api/v1/auth/sessions')
    need(204, '/api/v1/auth/logout', method='POST')
    need(401, '/api/v1/auth/me')
    need(404, '/api/v1/auth/refresh', method='POST')
    print('Local TLS/cookie, owner+device fences, protected bookshelf, and logout smoke passed.')


if __name__ == '__main__':
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--origin', required=True)
    p.add_argument('--ca', required=True, help='isolated test CA PEM')
    p.add_argument('--fixture-user', required=True)
    args = p.parse_args()
    check(args.origin, args.ca, args.fixture_user, getpass.getpass('Synthetic fixture password: '))
