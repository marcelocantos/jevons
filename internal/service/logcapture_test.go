package service

import (
	"bytes"
	"sync"
)

// syncBuffer is where a test captures the service log. The service's own
// goroutines write to the log while the test reads it, so a bare
// bytes.Buffer or strings.Builder races (log serialises its writers, not the
// test's reads).
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (s *syncBuffer) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Len()
}
