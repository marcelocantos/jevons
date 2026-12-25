# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
# Isolated short utterances with gaps of room (or TV) between: look-alike phrases, and snippets of 0.35-1.3 s cut from read speech at quiet points.
import sys,os,glob,numpy as np,multiprocessing as mp; sys.path.insert(0,os.path.dirname(__file__)); from feat2 import *
import feat2
L=S+'/data/libri/LibriSpeech/'
def snip(rng,files):
    x=load(files[rng.integers(len(files))]); l=frames(x); n=int(rng.uniform(17,65)); 
    if len(l)<n+40: return x[:n*320]
    c=rng.integers(0,len(l)-n-20,8); a=min(c,key=lambda i:l[i]+l[i+n]); return x[a*320:(a+n)*320]
def job(a):
    i,test=a; rng=np.random.default_rng(i+(5*10**6 if test else 0))
    if feat2.E is None: feat2.E=Emb()
    sp=sorted(glob.glob(L+'dev-clean/*'))[28:] if test else sorted(glob.glob(L+'dev-clean/*'))[:28]+sorted(glob.glob(L+'dev-other/*'))+sorted(glob.glob(L+'test-*/*'))
    adv=sorted(glob.glob(S+'/tts/adv_train/*.wav')); parts=[np.zeros(16000,np.float32)]; tot=0
    while tot<60*16000:
        if not test and rng.random()<.4: v=load(adv[rng.integers(len(adv))])
        else: v=snip(rng,sorted(glob.glob(sp[rng.integers(len(sp))]+'/*/*.flac')))
        v=reverb(v,rng) if rng.random()<.85 else np.pad(v,(0,4000)); v=v/max(arms(v),1)*np.exp(rng.uniform(np.log(250),np.log(4000))); parts+= [v,np.zeros(int(rng.uniform(.4,2)*16000),np.float32)]; tot+=len(parts[-1])+len(v)
    x=np.concatenate(parts); b,k=T.bg(rng,len(x),not test) if len(x)<T.rh-1 else (np.zeros(len(x)),'quiet')
    if k=='tv': b=b/max(arms(b),1)*rng.uniform(30,300)
    x=np.clip(x+b,-32768,32767); 
    if test: x[:60*16000].astype('<i2').tofile(S+f'/iso_test/{i:03}.pcm')
    return feat2.E(x).astype(np.float16)
if __name__=='__main__':
    os.makedirs(S+'/iso_test',exist_ok=True)
    with mp.get_context('fork').Pool(10) as p: ne=p.map(job,[(i,False) for i in range(700)],chunksize=5); p.map(job,[(i,True) for i in range(20)])
    d=np.load(S+'/feats2.npz'); n,o=d['neg'],d['off']; o2=o[-1]+np.cumsum([len(x) for x in ne]); np.savez(S+'/feats3.npz',pos=d['pos'],neg=np.concatenate([n]+ne),off=np.concatenate([o,o2])); print(sum(map(len,ne))*.08/3600,'h isolated')
