# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
import sys,struct,numpy as np
H=np.load(sys.argv[1]); h=H['W1'].shape[1]; b=struct.pack('<if',h,float(sys.argv[2]))+H['W1'].astype('<f4').tobytes()+H['b1'].astype('<f4').tobytes()+H['W2'].astype('<f4').tobytes()+H['b2'].astype('<f4').tobytes(); open(sys.argv[3],'wb').write(b); print(h,len(b))
