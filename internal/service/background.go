// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"sync"
)

// background is the goroutines a component starts and leaves running after the
// call that started them returns: Open on Mac's and Play's launches (which
// answer a pad some seconds after its tap) and Open on Mac's watch for a
// command's end. They write into a session's databases when they finish, so
// they must not outlive what they write into. The component owns them:
// start refuses once stop has begun, hands each its context, which ends with
// stop, and stop returns only when every one has finished.
//
// The rule it holds the service to: whoever closes the databases stops the
// background first, and never while holding a lock the background takes (the
// session's or the server's), since stop waits for goroutines that take them.
// Server.Close stops the books before it closes any session; a lab session
// stops its own when it closes; a test stops its book before its links close.
type background struct {
	mu      sync.Mutex
	stopped bool
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

func newBackground() *background {
	ctx, cancel := context.WithCancel(context.Background())
	return &background{ctx: ctx, cancel: cancel}
}

// start runs fn on its own goroutine with the component's context, and says
// whether it did: after stop it does not.
func (g *background) start(fn func(ctx context.Context)) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return false
	}
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		fn(g.ctx)
	}()
	return true
}

// stop ends the context and waits for everything started. It is safe to call
// more than once, and on a nil background.
func (g *background) stop() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.stopped = true
	g.mu.Unlock()
	g.cancel()
	g.wg.Wait()
}
