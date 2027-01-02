package auth

import (
	"errors"
	"sync"
	"testing"
	"time"
)

type audit36Sink struct {
	mu         sync.Mutex
	rows       map[string]time.Time
	failDelete bool
	getOnce    sync.Once
	getEntered chan struct{}
	releaseGet chan struct{}
}

func (s *audit36Sink) Put(hash string, expiresAt time.Time, _ bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rows == nil {
		s.rows = map[string]time.Time{}
	}
	s.rows[hash] = expiresAt
	return nil
}

func (s *audit36Sink) Get(hash string) (time.Time, bool, bool, error) {
	if s.getEntered != nil {
		s.getOnce.Do(func() {
			close(s.getEntered)
			<-s.releaseGet
		})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.rows[hash]
	return exp, true, ok, nil
}

func (s *audit36Sink) Delete(hash string) error {
	if s.failDelete {
		return errors.New("db unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rows, hash)
	return nil
}

func (s *audit36Sink) DeleteAllExcept(keepHash string) error {
	if s.failDelete {
		return errors.New("db unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.rows {
		if k != keepHash {
			delete(s.rows, k)
		}
	}
	return nil
}

func TestAudit36_R04_RevokeFailingSinkStaysClosed(t *testing.T) {
	sink := &audit36Sink{rows: map[string]time.Time{}, failDelete: true}
	store := NewSessionStore()
	store.EnableSink(sink)

	id, err := store.CreateWithRemember(true)
	if err != nil {
		t.Fatalf("CreateWithRemember: %v", err)
	}
	if !store.Valid(id) {
		t.Fatalf("expected newly created session to be valid")
	}

	store.Revoke(id)
	if store.Valid(id) {
		t.Fatalf("R-04: session resurrected after Revoke with failing sink.Delete")
	}
}

func TestAudit36_R04_ConcurrentValidRevokeNoResurrection(t *testing.T) {
	sink := &audit36Sink{
		rows:       map[string]time.Time{},
		getEntered: make(chan struct{}),
		releaseGet: make(chan struct{}),
	}
	store := NewSessionStore()
	store.EnableSink(sink)

	id := "tok-audit36-race"
	_ = sink.Put(HashSessionID(id), time.Now().Add(time.Hour), true)

	validDone := make(chan bool, 1)
	go func() {
		validDone <- store.Valid(id)
	}()

	<-sink.getEntered
	store.Revoke(id)
	close(sink.releaseGet)

	if <-validDone {
		t.Fatalf("R-04: concurrent Valid returned true despite Revoke completing")
	}
	if store.Valid(id) {
		t.Fatalf("R-04: session remained valid after concurrent Revoke")
	}
}
