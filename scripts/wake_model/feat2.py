# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
# Features for the second training round -> feats2.npz (float16). Negatives are kept as whole row runs so the span can be varied.
import sys,os,glob,numpy as np,multiprocessing as mp; sys.path.insert(0,os.path.dirname(__file__)); from lib import *; import train as T
films={os.path.basename(f):f for f in sorted(glob.glob(S+'/data/f_*.wav'))+[S+'/data/suddenly.wav',S+'/data/john.wav']}
E=None
def posrows(a):
    global E
    if E is None:E=Emb()
    f,seed=a; rng=np.random.default_rng(seed); v=load(f); k=rng.uniform(.85,1.18); v=np.interp(np.arange(0,len(v)-1,k),np.arange(len(v)),v).astype(np.float32)
    v=reverb(v,rng) if rng.random()<.85 else np.pad(v,(0,4000)); lead=rng.integers(16000,32000); n=lead+len(v)+20000; b,kind=T.bg(rng,n); lvl=np.exp(rng.uniform(np.log(250),np.log(4000)))
    if kind=='tv':
        fl=films[rng.choice(list(films))]; i=sf.info(fl).frames; s=int(rng.integers(0,i-n)); b=reverb(sf.read(fl,start=s,frames=n,dtype='int16')[0].astype(np.float32),rng)[:n]; b=b/max(arms(b),1e-6)*lvl*10**(-rng.uniform(3,22)/20)
    x=b.copy(); x[lead:lead+len(v)]+=v/arms(v)*lvl; R=E(np.clip(x,-32768,32767)); end=lead+len(v)-4000; e=np.arange(len(R))*1280+12400
    j=np.where((e>=end-300)&(e<=end+4500))[0]; j=j[j>=9]
    return np.stack([R[q-9:q+1] for q in j]).astype(np.float16) if len(j) else np.zeros((0,10,96),np.float16)
def neg(a):
    global E
    if E is None:E=Emb()
    kind,arg,seed=a; rng=np.random.default_rng(seed)
    if kind=='lib':
        out=[];n=0
        for f in arg: out.append(load(f)); 
        x=np.concatenate(out)
    elif kind=='film': x=sf.read(arg[0],start=arg[1],frames=960000,dtype='int16')[0].astype(np.float32)
    else: x=arg
    if kind!='house' and rng.random()<.75: x=reverb(x,rng)
    x=x/max(arms(x),1e-6)*np.exp(rng.uniform(np.log(250),np.log(4000)))
    b=T.room[:T.rh]; b=np.resize(b,len(x)); x=x+b/rms(b)*rng.uniform(5,60)
    return E(np.clip(x,-32768,32767)).astype(np.float16)
if __name__=='__main__':
    L=S+'/data/libri/LibriSpeech/'; N=[]
    for sp in sorted(os.listdir(L+'dev-clean'))[:28]: N.append(('lib',sorted(glob.glob(f'{L}dev-clean/{sp}/*/*.flac')),len(N)))
    for d in('dev-other','test-clean','test-other'):
        for sp in sorted(os.listdir(L+d)): N.append(('lib',sorted(glob.glob(f'{L}{d}/{sp}/*/*.flac')),len(N)))
    for r in range(2):
        for f in films.values():
            for s in range(0,sf.info(f).frames-960000,960000): N.append(('film',(f,s),len(N)+r))
        for s in range(0,T.half-960000,960000): N.append(('film',(S+'/data/tv.wav',s),len(N)))
        for s in range(0,len(T.meet)-960000,960000): N.append(('x',T.meet[s:s+960000],len(N)))
        for s in range(0,len(T.house)-960000,960000): N.append(('house',T.house[s:s+960000],len(N)))
    A=sorted(glob.glob(S+'/tts/adv_train/*.wav'))
    for i in range(0,1000,40): N.append(('lib',A[i:i+40],len(N)))
    P=[(f,i) for i,f in enumerate(sorted(glob.glob(S+'/tts/pos_train/*.wav')))]; Y=sorted(glob.glob(S+'/tts/say_train/*.wav')); P=P*2+Y*24; P=[(f,i) for i,(f,_) in enumerate([p if isinstance(p,tuple) else (p,0) for p in P])]
    with mp.get_context('fork').Pool(10) as p: pos=np.concatenate(p.map(posrows,P,chunksize=20)); print('pos',pos.shape,flush=True); ne=p.map(neg,N,chunksize=2)
    print('neg hours',sum(map(len,ne))*.08/3600); off=np.cumsum([0]+[len(n) for n in ne]); np.savez(S+'/feats2.npz',pos=pos,neg=np.concatenate(ne),off=off)
