"""Strict non-secret verification helpers; no Docker I/O."""
import hashlib
import json
import re
import uuid

TABLES = ('app_settings','book_source_mappings','book_sources','bookmarks','books','chapter_source_overrides','chapters','reading_progress','replace_rules','source_failures','users')
H=re.compile(r'^[0-9a-f]{64}$')
class Refuse(Exception):
    pass
def require(ok, label):
    if not ok:
        raise Refuse(label)
def true_uuid(v):
    try: return isinstance(v,str) and str(uuid.UUID(v))==v and uuid.UUID(v).int!=0
    except (ValueError,AttributeError): return False
def stable(v):
    return json.dumps(v, sort_keys=True,separators=(',',':'),ensure_ascii=True)
def digest(v):
    return hashlib.sha256(stable(v).encode()).hexdigest()
def nonnegative(n):
    return type(n) is int and n>=0
def counts(x):
    require(isinstance(x,dict) and set(x)==set(TABLES) and all(nonnegative(n) for n in x.values()),'incomplete SQL or archive table set')
    return x
def snapshot(x):
    require(isinstance(x,dict) and set(x)=={'instance','family','pending','schema','tables','stable_users','sessions','jobs','active'},'SQL state incomplete')
    require(true_uuid(x['instance']) and x['family']=='ylreader-v2' and x['pending'] is False and x['schema'],'not a ready v2 SQL instance')
    require(all(nonnegative(x[n]) for n in ('sessions','jobs','active')) and x['active']<=x['jobs'],'SQL activity malformed')
    require(isinstance(x['stable_users'],str) and re.fullmatch(r'[a-f0-9]{32}',x['stable_users']),'account business digest malformed')
    require(isinstance(x['tables'],dict) and set(x['tables'])==set(TABLES),'SQL tables missing')
    for v in x['tables'].values():
        require(isinstance(v,list) and len(v)==2 and nonnegative(v[0]) and isinstance(v[1],str) and re.fullmatch(r'[0-9a-f]{32}',v[1]),'SQL table digest malformed')
    return x
def business(x):
    t=dict(snapshot(x)['tables'])
    t['users']=[t['users'][0],x['stable_users']]
    return {'tables':t,'schema':x['schema']}
def table_counts(x):
    return counts({k:v[0] for k,v in snapshot(x)['tables'].items()})
def report(x, operation):
    require(isinstance(x,dict) and x.get('operation')==operation and x.get('mode')=='application-only' and x.get('format')==2,'not the requested Format 2 report')
    for k in ('archive_sha256','manifest_sha256','library_inventory_sha256'):
        require(isinstance(x.get(k),str) and H.fullmatch(x[k]),'authenticated report digest missing')
    for k in ('source_instance','library_snapshot'):
        require(true_uuid(x.get(k)),'authenticated report identity missing')
    require(nonnegative(x.get('archive_bytes')) and x['archive_bytes']>0,'invalid archive length')
    if operation=='restore': require(true_uuid(x.get('target_instance')) and x['target_instance']!=x['source_instance'],'invalid restore target identity')
    n,b=(x.get(k,0) for k in ('library_objects_required','library_bytes_not_archived'))
    require(nonnegative(n) and nonnegative(b) and (n>0 or b==0),'invalid zero/object fields')
    excluded=x.get('excluded_counts')
    require(isinstance(excluded,dict) and all(k in excluded and nonnegative(excluded[k]) for k in ('browser_sessions','jobs')),'invalid exclusions')
    out={k:x[k] for k in ('archive_sha256','manifest_sha256','library_inventory_sha256','source_instance','library_snapshot','archive_bytes')}
    out.update(library_objects_required=n,library_bytes_not_archived=b,tables=counts(x.get('restorable_table_rows')),excluded=excluded)
    return out
def mounts(items):
    require(isinstance(items,list) and all(isinstance(x,dict) for x in items),'mount data missing')
    out={}
    keys={'Type','Source','Destination','RW','Mode','Propagation'}
    for x in items:
        require(keys<=x.keys() and isinstance(x['Destination'],str) and x['Destination'].startswith('/') and type(x['RW']) is bool and x['Source'],'mount attributes missing')
        require(x['Destination'] not in out,'duplicate mount target')
        if x['Type']=='volume': require(x.get('Driver')=='local' and bool(x.get('Name')),'unknown volume mount')
        out[x['Destination']]=dict(x)
    return out
def dependency(i):
    state=i.get('State') or {}
    require(state.get('Status')=='running' and all(i.get(k) for k in ('Id','Image')) and state.get('StartedAt'),'dependency not running')
    return {'id':i['Id'],'image':i['Image'],'started':state['StartedAt'],'mounts':mounts(i.get('Mounts')),'networks':i['NetworkSettings']['Networks']}
def one_shot(i):
    return (i.get('State') or {}).get('Status')=='exited' and i['State'].get('ExitCode')==0 and not i['State'].get('Error')
def ongoing(i, worker):
    s=i.get('State') or {}
    if s.get('Status')!='running' or not s.get('Pid'): return False
    h=s.get('Health')
    if h is not None: return h.get('Status')=='healthy'
    # Worker lifecycle only; authenticated App /readyz and separate runtime
    # socket probes are required before reporting full readiness.
    return worker and not (i.get('Config',{}).get('Healthcheck') or {}).get('Test')
def implicit_permission_mount(m, declared, volume, attached, wanted, used):
    return (m['Destination']==wanted=='/var/lib/postgresql/data' and wanted in declared and
        m.get('Type')=='volume' and m.get('Driver')=='local' and m.get('RW') is True and
        re.fullmatch(r'[a-f0-9]{64}',m.get('Name','')) is not None and m['Name'] not in used and
        volume.get('Name')==m['Name'] and volume.get('Driver')=='local' and volume.get('Scope')=='local' and
        not volume.get('Options') and set(volume.get('Labels') or {})<={'com.docker.volume.anonymous'} and
        len(attached)==1)
