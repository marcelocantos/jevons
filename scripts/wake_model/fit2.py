# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
import sys,os,numpy as np,torch; sys.path.insert(0,os.path.dirname(__file__)); S=os.environ['WAKE_MODEL_DIR']
span=int(sys.argv[1]); hid=int(sys.argv[2]); out=sys.argv[3]; torch.manual_seed(0); torch.set_num_threads(6)
d=np.load(S+'/feats4.npz'); P=torch.tensor(d['pos'][:,10-span:].astype(np.float32)).reshape(-1,span*96); N=torch.tensor(d['neg'].astype(np.float32)); off=d['off']
start=torch.tensor(np.concatenate([np.arange(a,b-span+1) for a,b in zip(off[:-1],off[1:])])); mu=N.mean(0).repeat(span); sd=N.std(0).repeat(span)+1e-3
g=torch.arange(span); win=lambda i:N[start[i][:,None]+g].reshape(len(i),-1)
m=torch.nn.Sequential(torch.nn.Linear(span*96,hid),torch.nn.ReLU(),torch.nn.Dropout(.2),torch.nn.Linear(hid,1)); opt=torch.optim.AdamW(m.parameters(),1e-3,weight_decay=.05); z=lambda x:(x-mu)/sd
hard=torch.randint(0,len(start),(20000,)); F=torch.nn.functional.binary_cross_entropy_with_logits
for ep in range(10):
    for q in opt.param_groups:q['lr']=1e-3*(1-ep/11)
    m.train()
    for _ in range(1200):
        i=torch.randint(0,len(P),(256,)); a=torch.randint(0,len(start),(512,)); b=hard[torch.randint(0,len(hard),(512,))]
        x=torch.cat([P[i],win(a),win(b)]); y=torch.cat([torch.ones(256),torch.zeros(1024)]); l=F(m(z(x))[:,0],y,reduction='none'); w=torch.cat([torch.full((256,),2.),torch.ones(1024)]); opt.zero_grad(); (l*w).mean().backward(); opt.step()
    m.eval()
    with torch.no_grad(): s=torch.cat([m(z(win(torch.arange(k,min(k+40000,len(start))))))[:,0] for k in range(0,len(start),40000)]); hard=torch.topk(s,40000).indices; ps=m(z(P))[:,0]
    h=len(start)*.08/3600; th=torch.quantile(ps[torch.randperm(len(ps))[:100000]],.1); print(ep,'neg windows>0: %.4f%%'%(100*(s>0).float().mean()),'above the positives 10th pct /h: %.0f'%((s>th).sum()/h),flush=True)
W1=(m[0].weight.T/sd[:,None]).detach().numpy(); b1=(m[0].bias-m[0].weight@(mu/sd)).detach().numpy()
np.savez(out,W1=W1.astype(np.float32),b1=b1.astype(np.float32),W2=m[3].weight[0].detach().numpy()[:,None].astype(np.float32),b2=m[3].bias.detach().numpy().astype(np.float32))
