# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
# The backgrounds every step mixes in: the first half of each is for fitting, the second for judging.
import sys,os,glob,numpy as np,multiprocessing as mp
sys.path.insert(0,os.path.dirname(__file__)); from lib import *
film=load(S+'/data/tv.wav'); room=load(sorted(glob.glob(S+'/data/dl/**/ch01.wav',recursive=True))[0]); meet=load(S+'/data/IS1009a.arr.wav'); house=np.concatenate([(lambda y:y/rms(y)*300)(load(S+f'/data/dl/{z}/ch01.wav')) for z in('NFIELD','NPARK','OHALLWAY','OOFFICE','PCAFETER','TBUS')])
half=len(film)//2; film2=np.concatenate([load(S+'/data/suddenly.wav'),load(S+'/data/john.wav')]); rh=len(room)//2
E=None
def bg(rng,n,train=True):
    k=rng.random(); a=0 if train else 1
    if k<.55: x=room[a*rh:(a+1)*rh]; s=rng.integers(0,len(x)-n); y=x[s:s+n]; return y/rms(y)*np.exp(rng.uniform(np.log(8),np.log(70))),'quiet'
    x=film[a*half:(a+1)*half]; s=rng.integers(0,len(x)-n); y=reverb(x[s:s+n],rng)[:n]; return y,'tv'
