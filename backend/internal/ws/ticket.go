package ws

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"sync"
	"time"
)

// ticketTTL is how long an issued WS auth ticket remains valid if unused.
const ticketTTL = 30 * time.Second

// ticketStore tracks short-lived, single-use tickets that authenticate a
// WebSocket upgrade without putting the long-lived API token in the URL
// (query strings leak into reverse-proxy/access logs and browser history).
type ticketStore struct {
	mu      sync.Mutex
	tickets map[string]ticketEntry // ticket -> entry
	ttl     time.Duration
}

// newTicketStore creates an empty ticket store using the default TTL.
func newTicketStore() *ticketStore {
	return newTicketStoreWithTTL(ticketTTL)
}

// newTicketStoreWithTTL is like newTicketStore but allows overriding the TTL,
// used by tests to exercise expiry without sleeping 30s.
func newTicketStoreWithTTL(ttl time.Duration) *ticketStore {
	return &ticketStore{tickets: make(map[string]ticketEntry), ttl: ttl}
}

// issue mints a new random, single-use ticket valid for ttl. It also
// opportunistically sweeps expired entries so the map doesn't grow unbounded
// if tickets are minted but never consumed.
func (s *ticketStore) issue(admin bool, actor string) (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate ticket: %w", err)
	}
	ticket := base64.RawURLEncoding.EncodeToString(buf)

	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	for t, e := range s.tickets {
		if now.After(e.expiry) {
			delete(s.tickets, t)
		}
	}
	s.tickets[ticket] = ticketEntry{expiry: now.Add(s.ttl), admin: admin, actor: actor}
	return ticket, nil
}

// consume looks up ticket and reports whether it was present and not yet
// expired. The ticket is deleted regardless of the outcome, so it is always
// single-use — replaying an expired or already-used ticket always fails.
func (s *ticketStore) consume(ticket string) (ticketEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	e, ok := s.tickets[ticket]
	delete(s.tickets, ticket)
	if !ok || time.Now().After(e.expiry) {
		return ticketEntry{}, false
	}
	return e, true
}

// IssueTicket mints a new short-lived, single-use ticket for authenticating
// a WebSocket upgrade. See ticketStore for details.
func (h *Hub) IssueTicket() (string, error) {
	return h.tickets.issue(false, "")
}

// ConsumeTicket validates and consumes a ticket previously returned by
// IssueTicket. It returns true iff the ticket existed and had not expired.
func (h *Hub) ConsumeTicket(ticket string) bool {
	_, ok := h.tickets.consume(ticket)
	return ok
}

// IssueTicketFor is IssueTicket with an admin flag and the minting actor. Only
// admin tickets open the provider login terminal (ConsumeAdminTicket).
func (h *Hub) IssueTicketFor(admin bool, actor string) (string, error) {
	return h.tickets.issue(admin, actor)
}

// ConsumeAdminTicket consumes ticket and returns the minting actor, ok only if
// it existed, was unexpired and was minted by an admin (full API token) caller.
// A non-admin ticket is still consumed (single-use).
func (h *Hub) ConsumeAdminTicket(ticket string) (actor string, ok bool) {
	e, ok := h.tickets.consume(ticket)
	if !ok || !e.admin {
		return "", false
	}
	return e.actor, true
}

// ticketEntry is what the store remembers about an issued ticket.
type ticketEntry struct {
	expiry time.Time
	admin  bool
	actor  string
}
