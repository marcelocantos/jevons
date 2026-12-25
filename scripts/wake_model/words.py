# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
# What the module's own rule makes of the recogniser's readings: wake, near (sent to Soniox to be heard again), or missed.
import re,json,sys,os,collections; S=os.environ['WAKE_MODEL_DIR']
W=json.load(open(os.path.dirname(os.path.abspath(__file__))+'/../../internal/padmod/wake_words.json'))
def toks(t): return [w for w in re.sub(r"[^a-z' ]"," ",t.lower()).replace("'","").split() if w]
def has(t,pat):
    w=toks(t); return any(all(re.fullmatch(p,w[i+j]) for j,p in enumerate(pat)) for i in range(len(w)-len(pat)+1))
def verdict(readings):
    r=[x.strip() for x in readings.split('|')][:3]  # the app asks for three
    if has(r[0],W['pattern']): return 'wake'
    if has(r[0],W['confirm']) and any(has(x,W['pattern']) for x in r[1:]): return 'wake'
    return 'near' if has(r[0],W['near']) else 'miss'
def clips(f):
    out={}
    for l in open(f):
        p=l.rstrip('\n').split('\t')
        if p[0]=='clip': out[p[1][:-4]]=(verdict(p[5]),int(p[2]),int(p[3]),int(p[4]),p[5])
    return out
if __name__=='__main__':
    c=clips(sys.argv[1]); g=collections.defaultdict(collections.Counter)
    for n,v in c.items(): g[n.split('_',1)[1]][v[0]]+=1
    for k,v in sorted(g.items()): print(k,dict(v),'wake %.0f%%'%(100*v['wake']/sum(v.values())))
    print('speed: audio/time',sum(v[1] for v in c.values())/sum(v[2] for v in c.values()))
