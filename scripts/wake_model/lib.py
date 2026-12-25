# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
import numpy as np,soundfile as sf,glob,os
from scipy.signal import fftconvolve
S=os.environ['WAKE_MODEL_DIR']; A=os.path.dirname(os.path.abspath(__file__))+'/../../android/app/src/main/assets/voice/'
from ai_edge_litert.interpreter import Interpreter
class Emb:
    def __init__(s):
        s.m=Interpreter(A+'melspectrogram.tflite',num_threads=1); s.e=Interpreter(A+'embedding_model.tflite',num_threads=1); s.b=0; s.l=0
    def mel(s,x):
        if len(x)!=s.l: s.m.resize_tensor_input(0,[1,len(x)],strict=False); s.m.allocate_tensors(); s.l=len(x)
        s.m.set_tensor(s.m.get_input_details()[0]['index'],x.astype(np.float32)[None]); s.m.invoke()
        return s.m.get_tensor(s.m.get_output_details()[0]['index']).reshape(-1,32)/10+2
    def __call__(s,x):  # int16-scaled; row k covers samples k*1280 .. +12400
        M=[];L=480000
        for a in range(0,len(x),L):
            c=x[max(0,a-480):a+L]
            if len(c)>640: M.append(s.mel(c))
        M=np.concatenate(M); n=(len(M)-76)//8+1
        if n<=0: return np.zeros((0,96),np.float32)
        out=[]
        for d in range(0,n,64):
            b=min(64,n-d)
            if b!=s.b: s.e.resize_tensor_input(0,[b,76,32,1]); s.e.allocate_tensors(); s.b=b
            s.e.set_tensor(s.e.get_input_details()[0]['index'],np.stack([M[(d+r)*8:(d+r)*8+76] for r in range(b)])[...,None].astype(np.float32)); s.e.invoke()
            out.append(s.e.get_tensor(s.e.get_output_details()[0]['index']).reshape(b,96).copy())
        return np.concatenate(out)
SPAN=6
def windows(R): return np.lib.stride_tricks.sliding_window_view(R,(SPAN,96)).reshape(-1,SPAN*96) if len(R)>=SPAN else np.zeros((0,SPAN*96),np.float32)
def rms(x): return float(np.sqrt(np.mean(np.square(x,dtype=np.float64))+1e-9))
def arms(x):  # active level: mean over 20 ms frames within 20 dB of the loudest
    f=x[:len(x)//320*320].reshape(-1,320).astype(np.float64); l=np.sqrt((f**2).mean(1)+1e-9); return float(np.sqrt((l[l>l.max()*.1]**2).mean()))
def load(p):
    x,r=sf.read(p,dtype='int16'); 
    if x.ndim>1:x=x[:,0]
    if r!=16000:
        from scipy.signal import resample_poly
        from math import gcd
        g=gcd(r,16000); x=resample_poly(x.astype(np.float32),16000//g,r//g)
    return np.asarray(x,np.float32)
_r=None
def rirs():
    global _r
    if _r is None:
        _r=[]
        for f in sorted(glob.glob(S+'/data/rir/**/*.wav',recursive=True)):
            h=load(f); h=h[max(0,np.argmax(np.abs(h))-16):][:16000]; _r.append(h/np.sqrt((h**2).sum()))
    return _r
def reverb(x,rng,lo=0,hi=None):
    R=rirs(); h=R[rng.integers(lo,hi or len(R))]; return fftconvolve(x,h)[:len(x)+4000]
def frames(x): f=x[:len(x)//320*320].reshape(-1,320); return np.sqrt((np.clip(np.rint(f),-32768,32767).astype(np.float64)**2).mean(1))
def stretches(L,floor=180,ratio=2.6,answer=20):
    """The app's gate, frame levels in, [(first frame incl. preroll, begin, end)] out. answer: frames the recogniser takes to settle after a stretch."""
    out=[];rec=[False]*6;at=0;voiced=False;quiet=0;mine=None;busy=0;lev=[];pre=0
    for i,l in enumerate(L):
        lev.append(l); room=min(lev[-150:]); loud=l>max(floor,room*ratio); rec[at]=loud; at=(at+1)%6
        if not voiced:
            if sum(rec)>=4: voiced=True;quiet=0
        else: quiet=0 if loud else quiet+1
        def rest():
            nonlocal voiced,quiet,rec; voiced=False;quiet=0;rec=[False]*6
        if mine is None:
            if voiced:
                if i>=busy: mine=(max(pre,i-39),i); 
                else: rest()
            continue
        if quiet>=45 or i-mine[1]>=600: out.append((mine[0],mine[1],i+1)); mine=None; busy=i+answer; pre=i+1; rest()
    if mine: out.append((mine[0],mine[1],len(L)))
    return out
