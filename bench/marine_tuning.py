"""Reproducible SKU-recovery benchmark against the actual master form API.

Labels are source SKUs, not human judgements of interchangeable marine parts.
No source SKU/ASIN is present in the draft. Similar variants stay in one split.
"""
import argparse
from collections import defaultdict
import hashlib
import json
from pathlib import Path
import random
import re
import statistics
import time
from urllib.request import Request, urlopen


def terms(text):
    return re.findall(r'[a-z0-9]+', text.lower())


def family(title):
    return ' '.join(t for t in terms(title) if not any(c.isdigit() for c in t))[:60]


def cases(rows, per_category=8):
    categories = defaultdict(list)
    for row in rows:
        categories[row['category']].append(row)
    rng = random.Random(20261202)
    for category in sorted(categories):
        pool = categories[category]
        rng.shuffle(pool)
        for row in pool[:per_category]:
            title = [t for t in terms(row['title']) if t != row['source_sku']]
            description = re.sub(r'(?i)wilhelmsen product number\s*\d+\.?', '', row['description'])
            description = description.replace(row['source_sku'], '').replace(row['asin'], '')
            group = family(row['title'])
            split = 'validation' if int(hashlib.sha256(group.encode()).hexdigest()[:8],16) % 3 == 0 else 'training'
            for variant in ('title','specification'):
                name = ' '.join(title if variant == 'title' else title[:3])
                detail = '' if variant == 'title' else ' '.join(title[3:] + terms(description)[:12])
                yield {'target':row['sku'], 'family':group, 'split':split, 'variant':variant,
                       'draft':{'sku':'EVAL-MARINE','title':name,'description':detail[:1500],'category':category}}


def measure(base_url, rows, per_category, output, calibrate=False):
    report = {'kind':'synthetic source-SKU recovery, not a duplicate probability', 'cases':[]}
    if calibrate:
        with urlopen(Request(base_url.rstrip('/') + '/v1/items/calibrate',data=b'',method='POST'),timeout=90) as response:
            report['calibration']=json.load(response)
        print('Calibration: ' + json.dumps(report['calibration']),flush=True)
    with urlopen(base_url.rstrip('/') + '/v1/items/tuning',timeout=10) as response:
        report['active_tuning']=json.load(response)
    for index, case in enumerate(cases(rows, per_category),1):
        start = time.monotonic()
        req = Request(base_url.rstrip('/') + '/v1/items/check',data=json.dumps(case['draft']).encode(),
                      headers={'Content-Type':'application/json'})
        try:
            with urlopen(req,timeout=40) as response:
                result = json.load(response)
            matches = result.get('matches',[])
            rank = next((i for i,row in enumerate(matches,1) if row['sku']==case['target']),None)
            case.update(rank=rank,matches=matches)
        except Exception as error:
            case.update(rank=None,matches=[],error=str(error))
        case['latency_ms'] = 1000*(time.monotonic()-start)
        report['cases'].append(case)
        if index % 25 == 0:
            print(f'Evaluated {index} drafts',flush=True)
    def metrics(cases):
        n=len(cases)
        return {'queries':n,'top1':sum(c['rank']==1 for c in cases)/max(n,1),
                'recall_at_12':sum(c['rank'] is not None for c in cases)/max(n,1),
                'mrr_at_12':sum(1/c['rank'] if c['rank'] else 0 for c in cases)/max(n,1),
                'errors':sum('error' in c for c in cases),
                'p50_ms':statistics.median(c['latency_ms'] for c in cases) if n else 0}
    report['metrics']={key:metrics([c for c in report['cases'] if key=='all' or c['split']==key])
                       for key in ('all','training','validation')}
    Path(output).write_text(json.dumps(report,indent=2),encoding='utf-8')
    print(json.dumps(report['metrics'],indent=2),flush=True)


if __name__=='__main__':
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--url',default='http://127.0.0.1:8080')
    parser.add_argument('--dataset',default='data/marine/products.jsonl')
    parser.add_argument('--per-category',type=int,default=8)
    parser.add_argument('--output',default='/private/tmp/marine-tuning.json')
    parser.add_argument('--calibrate',action='store_true',help='Calibrate and persist validated weights before measuring')
    args=parser.parse_args()
    rows=[json.loads(line) for line in Path(args.dataset).read_text().splitlines()]
    measure(args.url,rows,args.per_category,args.output,args.calibrate)
