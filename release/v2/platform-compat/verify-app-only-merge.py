#!/usr/bin/env python3
"""Compare exact old/new already-rendered Compose on stdin file descriptors; never print env."""
import json,re,sys
from pathlib import Path

def check(old, new, expected):
    if not re.fullmatch(r'ylreader-platform-r1-local:[a-f0-9]{12}',expected):
        raise ValueError('expected fixed R1 tag is required')
    if 'app' not in old.get('services',{}) or 'app' not in new.get('services',{}):
        raise ValueError('App is missing')
    a,b=old['services']['app'],new['services']['app']
    if not re.fullmatch(r'ghcr\.io/dgulan/ylreader@sha256:[a-f0-9]{64}',str(a.get('image',''))):
        raise ValueError('old App must use a fixed published reference')
    if b.get('image')!=expected or a.get('image')==b.get('image'):
        raise ValueError('incorrect new App identity')
    if b.get('pull_policy')!='never' or b.get('privileged') or b.get('build') or b.get('network_mode')=='host':
        raise ValueError('unsafe App resource policy')
    old_image=a['image'];new_image=b['image']
    b['image']=old_image
    if old!=new:
        raise ValueError('a setting other than App image changed; inspect locally without disclosing config')
    return old_image,new_image

if __name__=='__main__':
    if len(sys.argv)!=4:
        raise SystemExit('usage: verify-app-only-merge.py OLD_CONFIG NEW_CONFIG EXACT_CANDIDATE_LOCAL_TAG')
    try:
        old,new=(json.loads(Path(x).read_text()) for x in sys.argv[1:3])
        first,second=check(old,new,sys.argv[3])
    except (ValueError,TypeError,KeyError,OSError) as e:
        # Do not expose JSON excerpts or other accidental environment data.
        raise SystemExit('REFUSE: App-only change not verified') from None
    print('APP_ONLY_MERGE_PASS',first,second)
