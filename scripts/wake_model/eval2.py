# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
# Held-out scenes and clips through today's gate, then any head. Rows are kept so heads can be compared cheaply.
import sys,os,glob,json,pickle,numpy as np,multiprocessing as mp; sys.path.insert(0,os.path.dirname(__file__)); from lib import *
MORE=45 # frames of sound from before the gate's own 0.8 s that the phrase model may look back at
E=None
def rows(a):
    global E
    if E is None:E=Emb()
    n,x=a; L=frames(x); return n,len(x)/16000,[(a0,b,e,max(0,a0-MORE),E(x[max(0,a0-MORE)*320:e*320])) for a0,b,e in stretches(L)]
def pcm(f): return np.fromfile(f,'<i2').astype(np.float32)
def build():
    import train as T; rng=np.random.default_rng(5); film,room,half,rh=T.film,T.room,T.half,T.rh
    meet=load(S+'/data/ES2004a.arr.wav'); tv=reverb(film[half:],rng)[:half]; sc=[]; q=room[rh:]
    for l in(8,20,60): sc.append((f'quiet {l}',q/rms(q)*l))
    for nm in('DKITCHEN','DWASHING'):
        y=load(S+f'/data/dl/{nm}/ch01.wav'); [sc.append((f'{nm[1:]} {l}',y/rms(y)*l)) for l in(150,400)]
    n=16000*60
    for l in(100,300,700,1500):
        y=tv/arms(tv)*l; m=meet/arms(meet)*l
        for i in range(0,len(y)-n+1,5*n): sc.append((f'tv {l}',y[i:i+5*n]))
        for i in range(0,len(m)-n+1,5*n): sc.append((f'talk {l}',m[i:i+5*n]))
    for f in sorted(glob.glob(S+'/iso_test/*.pcm')): sc.append(('isolated',pcm(f)))
    M=json.load(open(S+'/clips/meta.json'))
    with mp.get_context('fork').Pool(10) as p: A=p.map(rows,sc,chunksize=1); B=p.map(rows,[(m['name'],pcm(S+f'/clips/full/{m["name"]}.pcm')) for m in M],chunksize=8)
    pickle.dump((A,B),open(S+'/rows.pkl','wb'))
def scorer(p):
    H=dict(np.load(p)); sp=H['W1'].shape[0]//96
    def f(R):
        if len(R)<sp: return np.zeros(len(R))
        W=np.lib.stride_tricks.sliding_window_view(R,(sp,96)).reshape(-1,sp*96); h=np.maximum(0,W@H['W1']+H['b1']); return np.r_[np.zeros(sp-1)-99,(h@H['W2']+H['b2'])[:,0]]  # logit, by row
    return f
TRAINED=('none',)
def heldout():
    F=[f for d in('pos_test','vctk_test','say_test') for f in sorted(glob.glob(S+f'/tts/{d}/*.wav'))]; F=[f for f in F for _ in(0,1)]+[None]*40
    return [i for i,f in enumerate(F) if f is None or not os.path.basename(f).startswith(TRAINED)]
if __name__=='__main__':
    if not os.path.exists(S+'/rows.pkl'): build()
    A,B=pickle.load(open(S+'/rows.pkl','rb')); M={m['name']:m for m in json.load(open(S+'/clips/meta.json'))}; keep=set(heldout())
    for h in sys.argv[1:]:
        f=scorer(h); ps=[]
        for j,(n,_,r) in enumerate(B):
            if j not in keep: continue
            m=M[n]; best=-99
            for a,b,e,o,R in r:
                s=f(R)
                for k,v in enumerate(s):
                    t=o+(12400+k*1280)/320
                    if m['st']<t<m['en']+25: best=max(best,v)
            ps.append((n.split('_')[1],best))
        print('==',os.path.basename(h),len(ps),'held-out clips')
        for miss in(.01,.02,.05,.1):
            T=np.quantile([v for _,v in ps],miss); d={}
            for n,s,r in A:
                t=d.setdefault(n,[0,0,0]); t[0]+=s
                for a,b,e,o,R in r:
                    last=-99
                    for k,v in enumerate(f(R)):
                        if v>=T:
                            at=o*.02+(12400+k*1280)/16000
                            if at-last>1: t[1]+=1
                            last=at
            by={k:100*np.mean([v<T for q,v in ps if q==k]) for k in('quiet','tv','cmd')}
            print(f'miss {miss:.2f} T={T:.2f}',{k:round(v,1) for k,v in by.items()},'alarms/h:',{n:round(3600*t[1]/t[0]) for n,t in d.items() if n in('KITCHEN 400','WASHING 400','tv 300','tv 700','talk 700','isolated')})
