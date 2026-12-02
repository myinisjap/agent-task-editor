package ws

import (
	"testing"
	"time"
)

func TestTicketStore_IssueReturnsUniqueNonEmptyTickets(t *testing.T) {
	s := newTicketStore()

	t1, err := s.issue(false, "")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if t1 == "" {
		t.Fatal("expected non-empty ticket")
	}

	t2, err := s.issue(false, "")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if t2 == "" {
		t.Fatal("expected non-empty ticket")
	}
	if t1 == t2 {
		t.Fatal("expected unique tickets")
	}
}

func TestTicketStore_ConsumeIsSingleUse(t *testing.T) {
	s := newTicketStore()

	ticket, err := s.issue(false, "")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}

	if _, ok := s.consume(ticket); !ok {
		t.Fatal("expected first consume to succeed")
	}
	if _, ok := s.consume(ticket); ok {
		t.Fatal("expected second consume of same ticket to fail")
	}
}

func TestTicketStore_ConsumeUnknownTicketFails(t *testing.T) {
	s := newTicketStore()

	if _, ok := s.consume("does-not-exist"); ok {
		t.Fatal("expected consume of unknown ticket to fail")
	}
}

func TestTicketStore_ConsumeExpiredTicketFails(t *testing.T) {
	s := newTicketStoreWithTTL(10 * time.Millisecond)

	ticket, err := s.issue(false, "")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}

	time.Sleep(20 * time.Millisecond)

	if _, ok := s.consume(ticket); ok {
		t.Fatal("expected consume of expired ticket to fail")
	}
	// Also confirm it's gone (single-use even though expired).
	if _, ok := s.consume(ticket); ok {
		t.Fatal("expected second consume of expired ticket to fail")
	}
}

func TestTicketStore_IssueSweepsExpiredEntries(t *testing.T) {
	s := newTicketStoreWithTTL(10 * time.Millisecond)

	old, err := s.issue(false, "")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}

	time.Sleep(20 * time.Millisecond)

	if _, err := s.issue(false, ""); err != nil {
		t.Fatalf("issue: %v", err)
	}

	s.mu.Lock()
	_, stillPresent := s.tickets[old]
	s.mu.Unlock()
	if stillPresent {
		t.Fatal("expected expired ticket to be swept on subsequent issue()")
	}
}

func TestHub_IssueAndConsumeTicket(t *testing.T) {
	hub := NewHub()

	ticket, err := hub.IssueTicket()
	if err != nil {
		t.Fatalf("IssueTicket: %v", err)
	}
	if ticket == "" {
		t.Fatal("expected non-empty ticket")
	}
	if !hub.ConsumeTicket(ticket) {
		t.Fatal("expected ConsumeTicket to succeed")
	}
	if hub.ConsumeTicket(ticket) {
		t.Fatal("expected second ConsumeTicket to fail (single-use)")
	}
}

func TestHub_AdminTickets(t *testing.T) {
	h := NewHub()

	adm, _ := h.IssueTicketFor(true, "alice")
	if actor, ok := h.ConsumeAdminTicket(adm); !ok || actor != "alice" {
		t.Fatalf("admin ticket: actor=%q ok=%v", actor, ok)
	}
	if _, ok := h.ConsumeAdminTicket(adm); ok {
		t.Fatal("admin ticket must be single-use")
	}

	non, _ := h.IssueTicketFor(false, "bob")
	if _, ok := h.ConsumeAdminTicket(non); ok {
		t.Fatal("non-admin ticket must be rejected")
	}
	if h.ConsumeTicket(non) {
		t.Fatal("non-admin ticket must be consumed by the failed admin attempt")
	}

	// Plain consume accepts either kind (/ws, chat terminal).
	for _, admin := range []bool{true, false} {
		tk, _ := h.IssueTicketFor(admin, "x")
		if !h.ConsumeTicket(tk) {
			t.Fatalf("ConsumeTicket should accept admin=%v", admin)
		}
	}

	h.tickets = newTicketStoreWithTTL(10 * time.Millisecond)
	ex, _ := h.IssueTicketFor(true, "a")
	time.Sleep(20 * time.Millisecond)
	if _, ok := h.ConsumeAdminTicket(ex); ok {
		t.Fatal("expired admin ticket must be rejected")
	}
}
