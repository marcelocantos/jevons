# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
# Synthesises "Hey Jevons" and look-alikes with a many-speaker US voice; writes wavs only.
import sys,os,random,wave,multiprocessing as mp,numpy as np
from scipy.signal import resample_poly
S=sys.argv[1]
def job(a):
    global V
    i,spk,text,out,seed=a
    from piper import PiperVoice,SynthesisConfig
    if 'V' not in globals(): V=PiperVoice.load(S+'/piper/en_US-libritts_r-medium.onnx')
    r=random.Random(seed)
    c=SynthesisConfig(speaker_id=spk,length_scale=r.uniform(.8,1.3),noise_scale=r.uniform(.5,.9),noise_w_scale=r.uniform(.5,1.0))
    pcm=np.concatenate([x.audio_float_array for x in V.synthesize(text,c)])
    pcm=resample_poly(pcm,320,441)
    k=np.abs(pcm)>.01*np.abs(pcm).max(); ix=np.where(k)[0]; pcm=pcm[ix[0]:ix[-1]+800]
    with wave.open(out,'wb') as w: w.setnchannels(1);w.setsampwidth(2);w.setframerate(16000);w.writeframes((pcm/np.abs(pcm).max()*20000).astype('<i2').tobytes())
if __name__=='__main__':
    o=S+'/tts'; 
    for d in('pos_train','pos_dev','pos_test','adv_train','cmd_test'): os.makedirs(o+'/'+d,exist_ok=True)
    J=[];r=random.Random(1)
    P=['Hey [[dʒˈɛvənz]]','Hey, [[dʒˈɛvənz]].','Hey [[dʒˈɛvənz]]!','Hey [[dʒˈɛvɪnz]]']
    for i in range(2400): J.append((i,r.randrange(0,700),P[i%4],f'{o}/pos_train/{i:04}.wav',i))
    for i in range(150): J.append((i,r.randrange(700,800),P[i%4],f'{o}/pos_dev/{i:04}.wav',9000+i))
    for i in range(104): J.append((i,800+i,P[i%4],f'{o}/pos_test/{i:04}.wav',19000+i))
    C=['what is on today','send a message to Sam','show topic Sunday','how is the build going']
    for i in range(40): J.append((i,800+2*i,'Hey [[dʒˈɛvənz]], '+C[i%4]+'.',f'{o}/cmd_test/{i:04}.wav',29000+i))
    A=['Hey Evans','Hey Kevin','Hey Devon','Jevons','seven','Hey Siri','heavens','Hey Stevens','hey','they even have ones','Hey everyone','a given','hey guys','hey just wait','eleven','oven','Hey Google','say heaven','Hey Jennifer','hey Jeff']
    for i in range(1000): J.append((i,r.randrange(0,700),A[i%len(A)],f'{o}/adv_train/{i:04}.wav',39000+i))
    from piper import PiperVoice
    print(PiperVoice.load(S+'/piper/en_US-libritts_r-medium.onnx').phonemize('Hey Jevons'))
    with mp.Pool(10) as p: list(p.imap_unordered(job,J,chunksize=20))
