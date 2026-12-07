#!/usr/bin/env python3
"""Measure real HTTP requests, not synthetic or estimated results. Use a disposable sandbox."""
import argparse, concurrent.futures as cf, json, math, os, statistics, time, urllib.request, uuid
p=argparse.ArgumentParser();p.add_argument('--requests',type=int,default=1000);p.add_argument('--workers',type=int,default=16);p.add_argument('--output',default='benchmark.json');args=p.parse_args()
if args.requests<1 or args.workers<1:p.error('positive requests and workers required')
base=os.getenv('BASE_URL','http://127.0.0.1:8080');token=os.getenv('DEMO_TOKEN','pl_demo_local_only_2027');run=uuid.uuid4().hex
payload=json.dumps({'amount':100,'currency':'INR'}).encode()
def request(i):
    start=time.perf_counter();req=urllib.request.Request(base+'/v1/payments',data=payload,headers={'Authorization':'Bearer '+token,'Content-Type':'application/json','Idempotency-Key':run+'-'+str(i)},method='POST')
    try:
        with urllib.request.urlopen(req,timeout=60) as r: ok=r.status==201 and bool(json.load(r).get('id'))
    except Exception as e: return (False,(time.perf_counter()-start)*1000,str(e))
    return (ok,(time.perf_counter()-start)*1000,'')
start=time.perf_counter()
with cf.ThreadPoolExecutor(max_workers=args.workers) as pool: results=list(pool.map(request,range(args.requests)))
elapsed=time.perf_counter()-start;lat=sorted(t for ok,t,e in results if ok);success=len(lat)
report={'requests':args.requests,'workers':args.workers,'successful':success,'failed':args.requests-success,'elapsed_seconds':round(elapsed,3),'successful_requests_per_second':round(success/elapsed,2),'p50_ms':round(statistics.median(lat),3) if lat else None,'p95_ms':round(lat[math.ceil(.95*len(lat))-1],3) if lat else None,'first_error':next((e for ok,t,e in results if not ok),None)}
with open(args.output,'w') as f:json.dump(report,f,indent=2)
print(json.dumps(report,indent=2));raise SystemExit(0 if success==args.requests else 1)
