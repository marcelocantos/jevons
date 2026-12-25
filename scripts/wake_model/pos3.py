# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
# Positives from voices whose data allows a shipped derivative: libritts_r and vctk. No macOS voices.
import random; from feat2 import *
if __name__=='__main__':
    r=random.Random(2); pool=[('en_GB-vctk',s) for s in range(90)]*4+[('en_US-l2arctic',s) for s in range(24)]*5+[('en_US-arctic',s) for s in range(18)]*4+[('en_GB-semaine',s) for s in range(4)]*6
    ok=[i for i in range(3000) if r.choice(pool)[0] =='en_GB-vctk']
    P=sorted(glob.glob(S+'/tts/pos_train/0*.wav')+glob.glob(S+'/tts/pos_train/1*.wav')+glob.glob(S+'/tts/pos_train/2*.wav'))*2+[S+f'/tts/pos_train/x{i:04}.wav' for i in ok]*3
    print(len(ok),len(P)); P=[(f,i+2*10**6) for i,f in enumerate(P)]
    with mp.get_context('fork').Pool(10) as p: pos=np.concatenate(p.map(posrows,P,chunksize=20))
    d=np.load(S+'/feats3.npz'); np.savez(S+'/feats4.npz',pos=pos,neg=d['neg'],off=d['off']); print(pos.shape)
