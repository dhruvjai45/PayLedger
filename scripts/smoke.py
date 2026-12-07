#!/usr/bin/env python3
"""Exercise a running sandbox using only Python's standard library."""
import concurrent.futures as cf
import json, os, time, urllib.request, urllib.error, uuid
BASE=os.getenv('BASE_URL','http://127.0.0.1:8080')
TOKEN=os.getenv('DEMO_TOKEN','pl_demo_local_only_2027')
def call(path,method='GET',data=None,key=None,expect=200):
    h={'Authorization':'Bearer '+TOKEN,'Content-Type':'application/json'}
    if key: h['Idempotency-Key']=key
    req=urllib.request.Request(BASE+path,data=None if data is None else json.dumps(data).encode(),headers=h,method=method)
    try: res=urllib.request.urlopen(req,timeout=20)
    except urllib.error.HTTPError as e: res=e
    with res:
        raw=res.read(); assert res.status==expect,(path,res.status,raw)
        return json.loads(raw),res.headers

def main():
    assert call('/health')[0]['status']=='ok'
    key='smoke-'+uuid.uuid4().hex
    payload={'amount':1000,'currency':'INR'}
    with cf.ThreadPoolExecutor(max_workers=20) as pool:
        results=list(pool.map(lambda _:call('/v1/payments','POST',payload,key,201),range(100)))
    ids={p['id'] for p,h in results}; assert len(ids)==1
    assert sum(h.get('Idempotency-Replayed')=='true' for p,h in results)==99
    print('PASS: 100 requests / one payment / 99 replays')
    p=results[0][0]; path='/v1/payments/'+p['id']; call('/v1/payments','POST',{'amount':2000,'currency':'INR'},key,409)
    call(path+'/refunds','POST',{'amount':400},key+'-refund',201)
    call(path+'/refunds','POST',{'amount':400},key+'-refund',201)
    assert call(path)[0]['refunded']==400
    call(path+'/refunds','POST',{'amount':601},key+'-over',409)
    print('PASS: conflict, partial refund, replay and over-refund rejection')
    assert call('/v1/reconciliation')[0]['balanced']
    print('PASS: reconciliation')
    for _ in range(30):
        events=call('/v1/events')[0]
        if events and all(e['status']=='delivered' for e in events):break
        time.sleep(.3)
    else: raise AssertionError('expected all visible events delivered (use a fresh healthy demo database)')
    print('PASS: webhook delivery')
if __name__=='__main__':main()
