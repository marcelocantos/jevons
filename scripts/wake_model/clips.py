# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
# The fixed clip set: each "Hey Jevons" once in quiet and once under TV; what today's gate would hand the recogniser.
import sys,os,glob,json,numpy as np; sys.path.insert(0,os.path.dirname(__file__)); from lib import *
from train import film,room,half,rh
rng=np.random.default_rng(77); F=[f for d in('pos_test','vctk_test','say_test') for f in sorted(glob.glob(S+f'/tts/{d}/*.wav'))]
o=S+'/clips'; os.makedirs(o+'/full',exist_ok=True); os.makedirs(o+'/today',exist_ok=True); meta=[]
C=sorted(glob.glob(S+'/tts/cmd_test/*.wav'))
for i,(f,kind) in enumerate([(f,k) for f in F for k in('quiet','tv')]+[(f,'cmd') for f in C]):
    v=reverb(load(f),rng); lead=48000; n=lead+len(v)+32000; s=rng.integers(rh,len(room)-n); b=room[s:s+n]; b=b/rms(b)*20; lvl=float(np.exp(rng.uniform(np.log(300),np.log(2500)))); snr=None
    if kind=='tv': snr=float(rng.uniform(5,20)); s=rng.integers(half,len(film)-n); t=reverb(film[s:s+n],rng)[:n]; b=b+t/max(arms(t),1e-6)*lvl*10**(-snr/20)
    x=b.copy(); x[lead:lead+len(v)]+=v/arms(v)*lvl; x=np.clip(np.rint(x),-32768,32767).astype('<i2')
    st=lead//320; en=(lead+len(v)-4000)//320; name=f'{i:03}_{kind}_{f.split("/")[-2]}'
    r=[q for q in stretches(frames(x.astype(np.float32))) if q[1]<en and q[2]>st]
    x.tofile(f'{o}/full/{name}.pcm'); meta.append(dict(name=name,snr=snr,lvl=lvl,st=st,en=en,stretches=[list(map(int,q)) for q in r]))
    if r: x[r[0][0]*320:r[-1][2]*320].tofile(f'{o}/today/{name}.pcm')
json.dump(meta,open(o+'/meta.json','w')); print(len(meta),'gate missed',sum(not m['stretches'] for m in meta),'split',sum(len(m['stretches'])>1 for m in meta))
def save(n,y,l): y=y/arms(y)*l; np.clip(np.rint(y),-32768,32767).astype('<i2').tofile(S+'/clips/'+n+'.pcm')
save('tv700',reverb(film[half:half+4*60*16000],np.random.default_rng(5)),700)
y=load(S+'/data/ES2004a.arr.wav'); save('talk700',y[6*60*16000:10*60*16000],700)
y=load(S+'/data/dl/DKITCHEN/ch01.wav')[:4*60*16000]; np.clip(np.rint(y/rms(y)*400),-32768,32767).astype('<i2').tofile(S+'/clips/kitchen400.pcm')
