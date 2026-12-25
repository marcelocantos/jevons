# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
import sys,os,random,multiprocessing as mp; sys.path.insert(0,os.path.dirname(__file__))
import tts
from piper import PiperVoice,SynthesisConfig
C={}
def job(a):
    i,voice,spk,text,out,seed=a
    if voice not in C: C[voice]=PiperVoice.load(f'{sys.argv[1]}/piper/{voice}-medium.onnx')
    tts.V=C[voice]; tts.job((i,spk,text,out,seed))
if __name__=='__main__':
    o=sys.argv[1]+'/tts'; os.makedirs(o+'/vctk_test',exist_ok=True); r=random.Random(2); J=[]
    P=['Hey [[dʒˈɛvənz]]','Hey, [[dʒˈɛvənz]].','Hey [[dʒˈɛvənz]]!','Hey [[dʒˈɛvɪnz]]','hey [[dʒɛvənz]]']
    pool=[('en_GB-vctk',s) for s in range(90)]*4+[('en_US-l2arctic',s) for s in range(24)]*5+[('en_US-arctic',s) for s in range(18)]*4+[('en_GB-semaine',s) for s in range(4)]*6
    for i in range(3000): v,s=r.choice(pool); J.append((i,v,s,P[i%5],f'{o}/pos_train/x{i:04}.wav',70000+i))
    for i in range(38): J.append((i,'en_GB-vctk',90+i%19,P[i%5],f'{o}/vctk_test/{i:04}.wav',90000+i))
    J.sort(key=lambda j:j[1])
    with mp.Pool(10) as p: list(p.imap_unordered(job,J,chunksize=40))
