# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
import sys; sys.argv=sys.argv; from eval2 import *; import words
A,B=pickle.load(open(S+'/rows.pkl','rb')); M={m['name']:m for m in json.load(open(S+'/clips/meta.json'))}; keep=set(heldout()); W=words.clips(S+'/results/live.txt'); f=scorer(sys.argv[1]); LEAD=2.4
P=[]
for j,(n,_,r) in enumerate(B):
    if j not in keep or n not in W: continue
    m=M[n]; best=-99
    for a,b,e,o,R in r:
        for k,v in enumerate(f(R)):
            if o+(12400+k*1280)/320<m['en']+25: best=max(best,v)   # any hit up to the phrase's end starts the recogniser with 2.4 s before it
    P.append((n,W[n][0],best))
nw=[b for n,v,b in P if v=='wake']; nn=[b for n,v,b in P if v=='near']; print('held-out',len(P),'recogniser wakes today',len(nw),'near',len(nn),'lowest scores of those woken',np.round(sorted(nw)[:6],2),'near',np.round(sorted(nn)[:4],2))
scenes={}
S_={}
for n,s,r in A: S_.setdefault(n,[0,[]]); S_[n][0]+=s; S_[n][1]+=[(a,b,e,o,f(R)) for a,b,e,o,R in r]
names=['quiet 60','KITCHEN 400','WASHING 400','tv 300','tv 700','tv 1500','talk 300','talk 700','talk 1500','isolated']
print('%-22s'%'recogniser audio, %',*['%11s'%n for n in names]); print('%-22s'%'today',*['%11.0f'%(100*sum((e-a)*.02 for a,b,e,o,s in S_[n][1])/S_[n][0]) for n in names])
for T in(-4,-3.5,-3,-2.5,-2,-1,0):
    for cut in(None,2.0):
        o_=[]
        for n in names:
            t=0
            for a,b,e,o,s in S_[n][1]:
                hits=[o*.02+(12400+k*1280)/16000 for k,v in enumerate(s) if v>=T]; end=0; E_=e*.02
                for h in hits:
                    h=max(h,a*.02+.1); st=max(end,h-LEAD,a*.02); en=E_ if cut is None else min(E_,h+cut)
                    if en>st: t+=en-st; end=max(end,en)
            o_.append(100*t/S_[n][0])
        print('T=%4.1f %-15s'%(T,'to the end' if cut is None else 'cut 2 s after'),*['%11.1f'%v for v in o_],'| woken kept %d/%d near %d/%d all heard %.1f%%'%(sum(b>=T for b in nw),len(nw),sum(b>=T for b in nn),len(nn),100*np.mean([b>=T for _,_,b in P])))
