# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
# What the new path hands the recogniser for the same clips, and a second set with no room echo (a phone in the hand).
from eval2 import *; import shutil
T=-4.0; f=scorer('head_ship.npz'); A,B=pickle.load(open(S+'/rows.pkl','rb')); M=json.load(open(S+'/clips/meta.json')); keep=set(heldout())
for d in('casc','dry','drycasc'): os.makedirs(S+'/clips/'+d,exist_ok=True)
def cut(x,rows,out):
    for a,b,e,o,R in rows:
        for k,v in enumerate(f(R)):
            if v>=T:
                h=max(b,int(np.ceil((o*320+12400+k*1280)/320/8)*8)); x[max(a,h-130)*320:max(e,h)*320].astype('<i2').tofile(out); return True
    return False
n=0
for (name,_,r),m in zip(B,M): n+=cut(pcm(S+f'/clips/full/{name}.pcm'),r,S+f'/clips/casc/{name}.pcm')
print('reverberant set passed on',n,'of',len(M))
F=[g for d in('pos_test','vctk_test','say_test') for g in sorted(glob.glob(S+f'/tts/{d}/*.wav')) if not os.path.basename(g).startswith(TRAINED)]; rng=np.random.default_rng(3); n=t=0
for i,g in enumerate(F):
    v=load(g); x=rng.normal(0,15,48000+len(v)+28000); x[48000:48000+len(v)]+=v/arms(v)*np.exp(rng.uniform(np.log(300),np.log(2500))); x=np.clip(np.rint(x),-32768,32767).astype(np.float32); _,_,r=rows((i,x)); nm=f'{i:03}_dry_{g.split("/")[-2]}'
    t+=bool(r); x[r[0][0]*320:r[-1][2]*320].astype('<i2').tofile(S+f'/clips/dry/{nm}.pcm'); n+=cut(x,r,S+f'/clips/drycasc/{nm}.pcm')
print('dry set: gate',t,'passed on',n,'of',len(F))
